import { useCallback, useMemo, useRef, useState } from 'react'
import { ArrowRight, Bot, CheckCircle2, Circle, CloudUpload, FolderGit2, KeyRound, Rocket, Server, X } from 'lucide-react'
import { api } from '../api'
import { Widget } from '@workbench/ui'
import { usePolling, useFeatures, useLive, useLiveEvent, useShellChrome } from '@workbench/shell'
import { invalidateWidgetCache, isWidgetCacheFresh, readWidgetCache, writeWidgetCache } from './widgetCache'

/*
 * 「开始使用」清单 on the workbench (block id "getting-started").
 *
 * Every step is derived from existing data (hosts, projects, AI settings, sync status, panel auth),
 * so steps tick themselves off — also on another device once that data has synced. No new
 * persisted state: hiding the card adds the block to the workbench layout's hidden list, which
 * already syncs under the 「全局偏好与集成」(preferences) module, and 编辑布局 can bring it back.
 */

export const GETTING_STARTED_BLOCK = 'getting-started'

export interface OnboardingStep {
  id: string
  title: string
  desc: string
  icon: any
  optional?: boolean
  done: boolean
  action: string
  run: () => void
}

interface Facts {
  hosts: number | null
  projects: number | null
  aiReady: boolean | null
  syncConfigured: boolean | null
}

const count = (p: Promise<unknown[]>) => p.then((l) => (Array.isArray(l) ? l.length : 0)).catch(() => null)

const ONBOARDING_CACHE_KEY = 'getting-started'

/** Loads the facts behind the checklist; skips all network requests while the block is hidden. */
export function useOnboarding(active: boolean): { steps: OnboardingStep[] | null; hidden: boolean; layoutLoaded: boolean; reload: () => Promise<void> } {
  const { authStatus, setModule, openPanelSettings } = useShellChrome()
  const { enabled } = useFeatures()
  const { summary } = useLive()
  const [facts, setFacts] = useState<Facts | null>(() => readWidgetCache<Facts>(ONBOARDING_CACHE_KEY) ?? null)
  const projectsOn = enabled('projects')
  const layoutLoaded = !!summary
  const hidden = !layoutLoaded || (summary.layout.hidden?.includes(GETTING_STARTED_BLOCK) ?? false)
  const shouldFetch = active && !hidden

  const loadSeq = useRef(0)
  const load = useCallback(async (force = false) => {
    if (!force && isWidgetCacheFresh(ONBOARDING_CACHE_KEY, 30_000)) return
    const seq = ++loadSeq.current
    const [hosts, projects, aiReady, syncConfigured] = await Promise.all([
      projectsOn ? count(api<unknown[]>('/api/hosts')) : Promise.resolve(null),
      projectsOn ? count(api<unknown[]>('/api/projects-hub')) : Promise.resolve(null),
      api<{ has_key: boolean }>('/api/ai/settings')
        .then((s) => !!s.has_key)
        .catch(() => null),
      api<{ configured: boolean }>('/api/sync/status')
        .then((s) => !!s.configured)
        .catch(() => null),
    ])
    if (seq !== loadSeq.current) return
    const next = { hosts, projects, aiReady, syncConfigured }
    writeWidgetCache(ONBOARDING_CACHE_KEY, next)
    setFacts(next)
  }, [projectsOn])

  // Cheap local reads; only active while the workbench is on screen and the block is not hidden.
  usePolling(() => load(false), 120_000, shouldFetch)
  useLiveEvent((m) => {
    if (m.type === 'reset' || m.type === 'projects.changed') {
      invalidateWidgetCache(ONBOARDING_CACHE_KEY)
      if (shouldFetch) void load(true)
    }
  })

  const pwDone = authStatus ? Boolean(authStatus.password_enabled || authStatus.env_token_enabled) : null
  // Memoize steps so HomeModule's lead/blocks memos stay stable across unrelated renders.
  const steps = useMemo<OnboardingStep[] | null>(() => {
    if (hidden || !facts) return null
    const list: OnboardingStep[] = []
    if (facts.hosts !== null) {
      list.push({
        id: 'host',
        title: '添加第一台机器',
        desc: '通过 SSH 管理服务器，部署、终端、文件和监控都从这里开始。',
        icon: Server,
        done: facts.hosts > 0,
        action: '添加机器',
        run: () => void import('@workbench-modules/deploy/runtime').then((m) => m.openDeployHost({ kind: 'create', input: {} })),
      })
    }
    if (facts.projects !== null) {
      list.push({
        id: 'project',
        title: '导入一个项目',
        desc: '从本地目录、Git 地址或 GitHub 导入仓库，查看提交、CI 与部署实例。',
        icon: FolderGit2,
        done: facts.projects > 0,
        action: '去导入',
        run: () => setModule('projects'),
      })
    }
    if (facts.syncConfigured !== null) {
      list.push({
        id: 'sync',
        title: '开启多端同步与备份',
        desc: '连接对象存储，笔记、日程、项目等数据在多台设备间同步并加密备份。',
        icon: CloudUpload,
        done: facts.syncConfigured,
        action: '去设置',
        run: () => openPanelSettings('sync'),
      })
    }
    if (facts.aiReady !== null) {
      list.push({
        id: 'ai',
        title: '配置 AI 模型',
        desc: '用于文章摘要、热点解读、每周回顾和学习模块的 AI 功能。',
        icon: Bot,
        optional: true,
        done: facts.aiReady,
        action: '去配置',
        run: () => openPanelSettings('ai'),
      })
    }
    if (pwDone !== null) {
      list.push({
        id: 'password',
        title: '设置面板访问口令',
        desc: '只在本机使用可以跳过；需要从其他设备或经内网穿透访问时建议设置。',
        icon: KeyRound,
        optional: true,
        done: pwDone,
        action: '去设置',
        run: () => openPanelSettings('general'),
      })
    }
    return list
  }, [hidden, facts, pwDone, setModule, openPanelSettings])

  return { steps, hidden, layoutLoaded, reload: () => load(true) }
}

export function allStepsDone(steps: OnboardingStep[] | null): boolean {
  return !!steps && steps.length > 0 && steps.every((s) => s.done)
}

export function GettingStartedWidget({ steps, onDismiss }: { steps: OnboardingStep[]; onDismiss?: () => void }) {
  const done = steps.filter((s) => s.done).length
  const pct = Math.round((done / Math.max(1, steps.length)) * 100)
  // Open steps first, in their natural order; finished ones sink to the bottom.
  const ordered = [...steps.filter((s) => !s.done), ...steps.filter((s) => s.done)]
  return (
    <Widget
      title="开始使用"
      icon={Rocket}
      iconTone="bg-primary-soft text-primary-ink border-primary/20"
      meta={
        <span className="font-mono text-[12px] font-normal text-muted">
          {done}/{steps.length}
        </span>
      }
      actions={
        onDismiss && (
          <button type="button" onClick={onDismiss} className="ui-btn ui-btn-sm ui-btn-ghost text-muted hover:text-ink" title="隐藏后可在「编辑布局」中恢复">
            <X className="h-3.5 w-3.5" />
            不再显示
          </button>
        )
      }
    >
      <div className="px-4 pb-1 pt-3">
        <div className="h-1.5 overflow-hidden rounded-full bg-surface-strong" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label="完成进度">
          <div className="h-full rounded-full bg-primary transition-[width] duration-[var(--duration-slow)]" style={{ width: `${pct}%` }} />
        </div>
      </div>
      <ul className="grid grid-cols-1 gap-x-2 p-1.5 @[720px]:grid-cols-2">
        {ordered.map((s) => {
          const Icon = s.icon
          return (
            <li key={s.id} className="flex flex-wrap items-start gap-2.5 rounded-lg px-2.5 py-2.5 sm:flex-nowrap sm:gap-3">
              {s.done ? (
                <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-tone-ok" aria-label="已完成" />
              ) : (
                <Circle className="mt-0.5 h-4 w-4 shrink-0 text-muted-soft" aria-label="未完成" />
              )}
              <span className="min-w-0 flex-1 basis-[200px]">
                <span className={`flex items-center gap-1.5 text-[13px] font-medium ${s.done ? 'text-muted line-through decoration-muted-soft' : 'text-ink'}`}>
                  <Icon className="h-3.5 w-3.5 shrink-0 text-muted" strokeWidth={1.9} />
                  {s.title}
                  {s.optional && !s.done && <span className="rounded-sm bg-surface-strong px-1 text-[10px] font-normal text-muted">可选</span>}
                </span>
                {!s.done && <span className="mt-0.5 block text-[12px] leading-relaxed text-muted">{s.desc}</span>}
              </span>
              {!s.done && (
                <button type="button" onClick={s.run} className="ui-btn ui-btn-sm ml-6 shrink-0 sm:ml-0">
                  {s.action}
                  <ArrowRight className="h-3 w-3" />
                </button>
              )}
            </li>
          )
        })}
      </ul>
    </Widget>
  )
}
