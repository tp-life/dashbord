import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowUpRight, Bell, ChevronDown, ChevronRight, CircleCheck, Eye, EyeOff, GripVertical, LayoutGrid, ListChecks, Loader2 } from 'lucide-react'
import { api } from '../api'
import { HOME_MODULE, MERGED_META, ShellLayout, useSwitcherModules } from '../shell/Layout'
import { useFlip } from '../shell/motion'
import { useShell } from '../shell/context'
import { openLink, openTask, useLive, useLiveEvent, type ActivityItem, type Alert, type ModuleSummary, type Tone } from '../shell/live'
import { ActivityRow, fmtAgo, TaskRow, useModuleLabel } from './shared'
import { RUNTIME_LABEL } from '../components/ConnectorRuntime'
import { AgendaWidget, NotesWidget, RSSWidget, WIDGET_MODULES } from './HomeWidgets'

export const TONE_DOT: Record<Tone, string> = {
  ok: 'bg-tone-ok',
  warn: 'bg-tone-warn',
  error: 'bg-tone-error',
  info: 'bg-tone-info',
  muted: 'bg-tone-muted',
  unknown: 'bg-tone-muted',
}

export const TONE_TEXT: Partial<Record<Tone, string>> = {
  ok: 'text-tone-ok',
  warn: 'text-tone-warn',
  error: 'text-tone-error',
  info: 'text-tone-info',
}

const STATE_LABEL: Record<Tone, string> = {
  ok: '正常',
  warn: '需要关注',
  error: '异常',
  info: '进行中',
  muted: '',
  unknown: '状态未知',
}

const STATE_CHIP: Partial<Record<Tone, string>> = {
  ok: 'bg-tone-ok-soft text-tone-ok ring-1 ring-inset ring-tone-ok-line/80',
  warn: 'bg-tone-warn-soft text-tone-warn ring-1 ring-inset ring-tone-warn-line/80',
  error: 'bg-tone-error-soft text-tone-error ring-1 ring-inset ring-tone-error-line/80',
  info: 'bg-tone-info-soft text-tone-info ring-1 ring-inset ring-tone-info-line/80',
  unknown: 'bg-surface-sunken text-muted ring-1 ring-inset ring-hairline',
}

/** Subtle per-module identity tint for workbench card icons (works in both light & dark). */
const MODULE_ICON_TINT: Record<string, string> = {
  projects: 'bg-primary-soft text-primary border-tone-info-line/70',
  deploy: 'bg-violet-500/10 text-violet-400 border-violet-500/20',
  local: 'bg-tone-ok-soft text-tone-ok border-tone-ok-line/70',
  proxyd: 'bg-cyan-500/10 text-cyan-400 border-cyan-500/20',
  tailscale: 'bg-sky-500/10 text-sky-400 border-sky-500/20',
}

export function StateChip({ tone }: { tone: Tone }) {
  if (!STATE_LABEL[tone]) return null
  return (
    <span className={`inline-flex h-5 shrink-0 items-center gap-1.5 rounded-full px-2 text-[11px] font-medium ${STATE_CHIP[tone] || 'bg-surface-sunken text-muted'}`}>
      <span className={`h-1.5 w-1.5 rounded-full ${TONE_DOT[tone]}`} />
      {STATE_LABEL[tone]}
    </span>
  )
}

// ---------- module card ----------

function CardBody({ s, icon: Icon, editing }: { s: ModuleSummary; icon?: any; editing?: boolean }) {
  const { summary } = useLive()
  // External tools show both dimensions: the card state is 接入 (health + summary), this is 运行.
  const runtime = s.kind === 'connector' ? summary?.connectors.find((c) => c.id === s.module_id)?.runtime.state : undefined
  const tint = MODULE_ICON_TINT[s.module_id] || 'border-hairline bg-surface text-body'
  return (
    <>
      <div className="flex items-start gap-3 px-4 pt-4">
        {Icon && (
          <div
            className={`flex h-9 w-9 shrink-0 items-center justify-center rounded-lg border transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-hover:scale-[1.06] ${tint}`}
          >
            <Icon className="h-[18px] w-[18px]" strokeWidth={1.85} />
          </div>
        )}
        <div className="min-w-0 flex-1">
          <div className="flex items-center justify-between gap-2">
            <span className="truncate text-[14px] font-semibold text-ink transition-colors duration-[var(--duration-fast)] group-hover:text-primary">{s.title}</span>
            {!editing && <StateChip tone={s.state} />}
          </div>
          <div className="mt-0.5 flex items-center gap-1.5 text-[12px] text-muted">
            <span className="truncate">{s.headline || '\u00a0'}</span>
            {runtime && runtime !== 'unknown' && (
              <span className={`shrink-0 ${runtime === 'running' ? 'text-muted-soft' : runtime === 'failed' ? 'text-tone-error' : 'text-tone-warn'}`}>
                · 服务{RUNTIME_LABEL[runtime]}
              </span>
            )}
          </div>
        </div>
      </div>
      {s.error && (
        <div className="mx-4 mt-3 truncate rounded-md bg-tone-error-soft px-2.5 py-1 text-[12px] text-tone-error" title={s.error}>
          {s.error}
        </div>
      )}
      <dl className="mt-auto grid grid-cols-4 border-t border-hairline-soft bg-surface/40 pt-px">
        {s.metrics.slice(0, 4).map((m, i) => (
          <div key={m.key} className={`min-w-0 px-4 py-3 ${i > 0 ? 'border-l border-hairline-soft' : ''}`}>
            <dt className="truncate text-[11px] text-muted">{m.label}</dt>
            <dd className={`mt-0.5 truncate font-mono text-[15px] font-semibold tabular-nums ${TONE_TEXT[m.tone as Tone] || 'text-ink'}`} title={m.value}>
              {m.value}
              {m.unit && <span className="ml-0.5 text-[11px] font-normal text-muted">{m.unit}</span>}
            </dd>
          </div>
        ))}
        {s.metrics.length === 0 && <div className="col-span-4 px-4 py-3 text-[12px] text-muted-soft">暂无指标</div>}
      </dl>
    </>
  )
}

const CARD = 'ui-card flex min-h-[154px] flex-col overflow-hidden text-left'

/** A module card that opens the module. */
export function ModuleCard({ s, icon, onOpen, style }: { s: ModuleSummary; icon?: any; onOpen: () => void; style?: React.CSSProperties }) {
  return (
    <button type="button" onClick={onOpen} style={style} className={`${CARD} ui-card-link group`}>
      <CardBody s={s} icon={icon} />
    </button>
  )
}

// ---------- alerts ----------

const SEVERITY_RANK: Partial<Record<Tone, number>> = { error: 0, warn: 1 }

export function AlertsBar({ summaries, label }: { summaries: ModuleSummary[]; label: (id: string) => string }) {
  const [expanded, setExpanded] = useState(false)
  const alerts: (Alert & { module: string })[] = summaries
    .flatMap((s) => s.alerts.map((a) => ({ ...a, module: s.module_id })))
    .sort((a, b) => (SEVERITY_RANK[a.severity] ?? 2) - (SEVERITY_RANK[b.severity] ?? 2))

  if (alerts.length === 0) {
    return (
      <div className="ui-card flex items-center gap-2.5 px-4 py-3 text-[13px] text-body">
        <span className="flex h-5 w-5 items-center justify-center rounded-full bg-tone-ok-soft ring-1 ring-inset ring-tone-ok-line">
          <CircleCheck className="h-3.5 w-3.5 text-tone-ok" />
        </span>
        一切正常，没有需要处理的告警
      </div>
    )
  }
  const errors = alerts.filter((a) => a.severity === 'error').length
  const head = alerts.slice(0, 4)
  const rest = alerts.slice(4)
  const renderRow = (a: Alert & { module: string }) => (
    <li key={a.module + a.id}>
      <button
        type="button"
        disabled={!a.link}
        onClick={() => openLink(a.link)}
        className="ui-row-hover group flex h-10 w-full items-center gap-3 px-4 text-left"
      >
        <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${TONE_DOT[a.severity] || 'bg-tone-muted'}`} />
        <span className="min-w-0 flex-1 truncate">
          <span className="text-[13px] font-medium text-ink">{a.title}</span>
          {a.detail && <span className="ml-2 text-[12px] text-muted">{a.detail}</span>}
        </span>
        <span className="shrink-0 rounded-sm bg-surface-sunken px-1.5 py-px text-[11px] text-muted">{label(a.module)}</span>
        {a.link && <ChevronRight className="h-4 w-4 shrink-0 text-muted-soft transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-hover:translate-x-0.5 group-hover:text-primary" />}
      </button>
    </li>
  )
  return (
    <section aria-label="告警" className="ui-card overflow-hidden">
      <div className="flex h-10 items-center justify-between border-b border-hairline-soft bg-surface/50 px-4">
        <span className="flex items-center gap-2 text-[13px] font-semibold text-ink">
          <span className={`h-2 w-2 rounded-full ${errors ? 'bg-tone-error-bright' : 'bg-tone-warn-bright'}`} />
          需要关注
          <span className="font-mono text-[12px] font-normal text-muted">
            {alerts.length}
            {errors ? ` · ${errors} 项异常` : ''}
          </span>
        </span>
        {rest.length > 0 && (
          <button type="button" onClick={() => setExpanded((v) => !v)} className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[12px] text-muted hover:bg-surface-strong/70 hover:text-ink">
            {expanded ? '收起' : `全部 ${alerts.length} 项`}
            <ChevronDown className={`h-3.5 w-3.5 transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] ${expanded ? 'rotate-180' : ''}`} />
          </button>
        )}
      </div>
      <ul className="divide-y divide-hairline-soft">{head.map(renderRow)}</ul>
      {rest.length > 0 && (
        <div className="ui-collapse" data-open={expanded}>
          <div>
            <ul className="divide-y divide-hairline-soft border-t border-hairline-soft">{rest.map(renderRow)}</ul>
          </div>
        </div>
      )}
    </section>
  )
}

// ---------- layout editing ----------

interface Draft {
  order: string[]
  hidden: string[]
}

/** Moves id to the position of target within order. */
function moveTo(order: string[], id: string, target: string): string[] {
  if (id === target) return order
  const from = order.indexOf(id)
  const rest = order.filter((x) => x !== id)
  const at = rest.indexOf(target)
  rest.splice(from < order.indexOf(target) ? at + 1 : at, 0, id)
  return rest
}

function EditableGrid({
  draft,
  setDraft,
  byId,
  iconOf,
}: {
  draft: Draft
  setDraft: (fn: (d: Draft) => Draft) => void
  byId: Map<string, ModuleSummary>
  iconOf: (id: string) => any
}) {
  const [dragId, setDragId] = useState<string | null>(null)
  const [focusId, setFocusId] = useState<string | null>(null)
  const refs = useRef(new Map<string, HTMLDivElement>())
  const gridRef = useRef<HTMLDivElement | null>(null)
  const visible = draft.order.filter((id) => !draft.hidden.includes(id) && byId.has(id))
  const hidden = draft.order.filter((id) => draft.hidden.includes(id) && byId.has(id))

  useFlip(gridRef, draft.order.join(',') + '|' + draft.hidden.join(','))

  // Keep keyboard focus on the card that was just moved.
  useLayoutEffect(() => {
    if (focusId) refs.current.get(focusId)?.focus()
  }, [draft.order, focusId])

  const step = (id: string, dir: -1 | 1) => {
    const i = visible.indexOf(id)
    const target = visible[i + dir]
    if (!target) return
    setFocusId(id)
    setDraft((d) => ({ ...d, order: moveTo(d.order, id, target) }))
  }
  const setHidden = (id: string, hide: boolean) =>
    setDraft((d) => ({ ...d, hidden: hide ? [...d.hidden, id] : d.hidden.filter((x) => x !== id) }))

  return (
    <>
      <div className="mb-3 flex items-center gap-2 rounded-md border border-dashed border-primary/40 bg-primary-soft px-3 py-2 text-[12px] text-primary-ink">
        <GripVertical className="h-3.5 w-3.5" />
        拖动卡片调整顺序，或选中卡片后用方向键移动；点击眼睛图标隐藏。
      </div>
      <div ref={gridRef} className="grid gap-3 md:grid-cols-2">
        {visible.map((id, i) => (
          <div
            key={id}
            data-flip-id={id}
            ref={(el) => {
              if (el) refs.current.set(id, el)
              else refs.current.delete(id)
            }}
            tabIndex={0}
            draggable
            aria-label={`${byId.get(id)!.title}，第 ${i + 1} 个，共 ${visible.length} 个。方向键移动`}
            onDragStart={(e) => {
              setDragId(id)
              e.dataTransfer.effectAllowed = 'move'
              e.dataTransfer.setData('text/plain', id)
            }}
            onDragOver={(e) => {
              e.preventDefault()
              if (dragId && dragId !== id) setDraft((d) => ({ ...d, order: moveTo(d.order, dragId, id) }))
            }}
            onDragEnd={() => setDragId(null)}
            onDrop={(e) => e.preventDefault()}
            onKeyDown={(e) => {
              if (e.key === 'ArrowLeft' || e.key === 'ArrowUp') {
                e.preventDefault()
                step(id, -1)
              } else if (e.key === 'ArrowRight' || e.key === 'ArrowDown') {
                e.preventDefault()
                step(id, 1)
              }
            }}
            className={`${CARD} relative cursor-grab border-hairline-strong shadow-sm select-none active:cursor-grabbing ${
              dragId === id ? 'border-dashed border-primary opacity-50 shadow-none' : 'hover:border-muted-soft'
            }`}
          >
            <div className="pointer-events-none flex flex-1 flex-col opacity-90">
              <CardBody s={byId.get(id)!} icon={iconOf(id)} editing />
            </div>
            <div className="absolute right-2 top-2 flex items-center gap-0.5 rounded-md border border-hairline bg-canvas p-0.5 shadow-sm">
              <GripVertical className="h-4 w-4 text-muted-soft" aria-hidden />
              <button
                type="button"
                onClick={() => setHidden(id, true)}
                title="隐藏此卡片"
                aria-label="隐藏此卡片"
                className="ui-icon-btn h-7 w-7"
              >
                <EyeOff className="h-4 w-4" />
              </button>
            </div>
          </div>
        ))}
      </div>
      {hidden.length > 0 && (
        <div className="ui-enter mt-4 rounded-lg border border-hairline bg-surface p-4">
          <div className="ui-eyebrow mb-2">已隐藏</div>
          <div className="flex flex-wrap gap-2">
            {hidden.map((id) => (
              <button
                key={id}
                type="button"
                onClick={() => setHidden(id, false)}
                className="ui-btn h-7 text-[12px]"
              >
                <Eye className="h-3.5 w-3.5" /> {byId.get(id)!.title}
              </button>
            ))}
          </div>
        </div>
      )}
    </>
  )
}

// ---------- panels ----------

function Panel({ title, count, action, children }: { title: string; count?: number; action?: ReactNode; children: ReactNode }) {
  return (
    <section className="ui-card flex min-h-0 flex-col overflow-hidden">
      <div className="flex h-10 shrink-0 items-center justify-between border-b border-hairline-soft bg-surface/50 px-4">
        <h3 className="flex items-center gap-2 text-[13px]">
          {title}
          {count !== undefined && count > 0 && <span className="font-mono text-[12px] font-normal text-muted">{count}</span>}
        </h3>
        {action}
      </div>
      <div className="p-1.5">{children}</div>
    </section>
  )
}

function PanelSkeleton({ rows = 3 }: { rows?: number }) {
  return (
    <div className="space-y-3 px-3 py-3" aria-busy="true">
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="flex items-start gap-3">
          <div className="ui-skeleton h-4 w-4 rounded-full" />
          <div className="flex-1 space-y-1.5">
            <div className="ui-skeleton h-3 w-3/5" />
            <div className="ui-skeleton h-2.5 w-2/5" />
          </div>
        </div>
      ))}
    </div>
  )
}

function RecentActivity({ label, active }: { label: (id: string) => string; active: boolean }) {
  const { setCenterOpen } = useLive()
  const [items, setItems] = useState<ActivityItem[] | null>(null)
  const load = useCallback(async () => {
    try {
      const page = await api<{ items: ActivityItem[] }>('/api/activity?limit=8')
      setItems(page.items)
    } catch {
      setItems((prev) => prev ?? [])
    }
  }, [])
  useEffect(() => {
    if (active) load()
  }, [active, load])
  useLiveEvent((m) => {
    if (m.seq && m.activity) {
      const a = m.activity
      setItems((prev) => [a, ...(prev || []).filter((x) => x.seq !== a.seq)].slice(0, 8))
    } else if (m.type === 'activity.read' || m.type === 'activity.cleared' || m.type === 'reset') {
      load()
    }
  })
  return (
    <Panel
      title="最近活动"
      action={
        <button type="button" onClick={() => setCenterOpen(true)} className="inline-flex items-center gap-0.5 rounded-md px-1.5 py-0.5 text-[12px] text-muted hover:bg-surface hover:text-ink">
          全部 <ArrowUpRight className="h-3 w-3" />
        </button>
      }
    >
      {items === null ? (
        <PanelSkeleton rows={4} />
      ) : items.length === 0 ? (
        <div className="px-3 py-8 text-center text-[13px] text-muted">还没有活动记录</div>
      ) : (
        items.map((a) => <ActivityRow key={a.seq} a={a} label={label} onOpen={() => (a.link ? openLink(a.link) : setCenterOpen(true))} />)
      )}
    </Panel>
  )
}

// ---------- module panel (sidebar) ----------

/** The home module's sidebar panel: every module with its live state, plus workbench shortcuts. */
function HomePanel() {
  const { setModule } = useShell()
  const { summary, tasks, unread, setCenterOpen } = useLive()
  const metas = useSwitcherModules()
  const running = tasks.filter((t) => t.status === 'running').length
  const row = 'flex h-8 w-full items-center gap-2.5 rounded-md px-2.5 text-left text-[13px] text-body hover:bg-surface-strong/70 hover:text-ink'
  return (
    <div>
      <div className="ui-eyebrow px-2.5 pb-1.5 pt-1">模块状态</div>
      {metas.map((m) => {
        const s = summary?.summaries.find((x) => x.module_id === m.id)
        const Icon = m.icon
        return (
          <button key={m.id} type="button" onClick={() => setModule(m.id)} className={`${row} h-auto py-1.5`}>
            <Icon className="h-4 w-4 shrink-0 text-muted" strokeWidth={1.8} />
            <span className="min-w-0 flex-1">
              <span className="block truncate">{m.label}</span>
              {s?.headline && <span className="block truncate text-[11px] text-muted">{s.headline}</span>}
            </span>
            <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${s ? TONE_DOT[s.state] : 'bg-tone-muted'}`} title={s ? STATE_LABEL[s.state] : '加载中'} />
          </button>
        )
      })}
      <div className="ui-eyebrow px-2.5 pb-1.5 pt-4">工作台</div>
      <button type="button" onClick={() => setCenterOpen(true)} className={row}>
        <Bell className="h-4 w-4 shrink-0 text-muted" strokeWidth={1.8} />
        <span className="flex-1">通知中心</span>
        {unread > 0 && <span className="rounded-sm bg-tone-error-soft px-1.5 font-mono text-[11px] font-semibold leading-[18px] text-tone-error">{unread}</span>}
      </button>
      <div className={`${row} pointer-events-none`}>
        <ListChecks className="h-4 w-4 shrink-0 text-muted" strokeWidth={1.8} />
        <span className="flex-1">后台任务</span>
        <span className={`font-mono text-[11px] ${running ? 'text-tone-info' : 'text-muted'}`}>{running ? `${running} 运行中` : tasks.length || ''}</span>
      </div>
    </div>
  )
}

// ---------- page ----------

/** Workbench home page: alerts, module cards (sortable, hideable), tasks and recent activity. */
export function HomeModule({ active }: { active: boolean }) {
  const { setModule, notify } = useShell()
  const { summary, tasks, reloadSummary } = useLive()
  const metas = useSwitcherModules()
  const label = useModuleLabel()
  const [draft, setDraftState] = useState<Draft | null>(null)
  const [saving, setSaving] = useState(false)
  const setDraft = useCallback((fn: (d: Draft) => Draft) => setDraftState((d) => (d ? fn(d) : d)), [])

  if (!active) return null

  const iconOf = (id: string) => metas.find((m) => m.id === id)?.icon || MERGED_META[id]?.icon
  const summaries = summary?.summaries || []
  // Schedule and notes have their own widgets; the card grid holds the other modules.
  const cards = summaries.filter((s) => !WIDGET_MODULES.has(s.module_id))
  const byId = new Map(cards.map((s) => [s.module_id, s]))
  const hiddenNow = (summary?.layout.hidden || []).filter((id) => !WIDGET_MODULES.has(id))
  const visible = cards.filter((s) => !hiddenNow.includes(s.module_id))
  const alertCount = summaries.reduce((n, s) => n + s.alerts.length, 0)
  const running = tasks.filter((t) => t.status === 'running').length

  const startEdit = () => setDraftState({ order: summary?.layout.order || summaries.map((s) => s.module_id), hidden: [...hiddenNow] })
  const save = async () => {
    if (!draft) return
    setSaving(true)
    try {
      await api('/api/workspace/layout', { method: 'PUT', body: JSON.stringify(draft) })
      await reloadSummary()
      setDraftState(null)
    } catch (e: any) {
      notify(`保存布局失败：${e.message}`, true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <ShellLayout nav={<HomePanel />}>
      <div className="mb-6 flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1 className="text-2xl">{HOME_MODULE.label}</h1>
          <p className="mt-1 flex flex-wrap items-center gap-x-2 text-[13px] text-muted">
            {summary ? (
              <>
                <span>{summaries.length} 个模块</span>
                <span className="text-hairline-strong">·</span>
                <span className={alertCount ? 'text-tone-warn' : ''}>{alertCount ? `${alertCount} 项需要关注` : '没有告警'}</span>
                {running > 0 && (
                  <>
                    <span className="text-hairline-strong">·</span>
                    <span className="text-tone-info">{running} 个任务运行中</span>
                  </>
                )}
                <span className="text-hairline-strong">·</span>
                <span>汇总于 {fmtAgo(summary.generated_at)}</span>
              </>
            ) : (
              '所有模块与已接入工具的状态总览'
            )}
          </p>
        </div>
        {summary &&
          (draft ? (
            <div className="ui-enter flex items-center gap-2">
              <button type="button" onClick={() => setDraftState(null)} className="ui-btn">
                取消
              </button>
              <button type="button" onClick={save} disabled={saving} className="ui-btn ui-btn-primary">
                {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                保存布局
              </button>
            </div>
          ) : (
            <button type="button" onClick={startEdit} className="ui-btn">
              <LayoutGrid className="h-3.5 w-3.5" /> 编辑布局
            </button>
          ))}
      </div>

      {!summary ? (
        <div className="grid gap-3 md:grid-cols-2" aria-busy="true">
          {Array.from({ length: 4 }, (_, i) => (
            <div key={i} className={`${CARD} border-hairline p-4`}>
              <div className="flex items-center gap-3">
                <div className="ui-skeleton h-8 w-8 rounded-md" />
                <div className="flex-1 space-y-1.5">
                  <div className="ui-skeleton h-3.5 w-1/3" />
                  <div className="ui-skeleton h-2.5 w-1/2" />
                </div>
              </div>
              <div className="mt-auto grid grid-cols-4 gap-4 pt-6">
                {Array.from({ length: 4 }, (_, j) => (
                  <div key={j} className="ui-skeleton h-6" />
                ))}
              </div>
            </div>
          ))}
        </div>
      ) : draft ? (
        <EditableGrid draft={draft} setDraft={setDraft} byId={byId} iconOf={iconOf} />
      ) : (
        <div className="grid items-start gap-6 xl:grid-cols-[minmax(0,1fr)_360px]">
          <div className="min-w-0 space-y-4">
            <AlertsBar summaries={summaries} label={label} />
            <div className="grid items-start gap-4 lg:grid-cols-2">
              <AgendaWidget active={active} />
              <NotesWidget active={active} />
              <div className="lg:col-span-2">
                <RSSWidget active={active} />
              </div>
            </div>
            <div className="ui-stagger grid gap-3 md:grid-cols-2">
              {visible.map((s, i) => (
                <ModuleCard
                  key={s.module_id}
                  s={s}
                  icon={iconOf(s.module_id)}
                  onOpen={() => (MERGED_META[s.module_id] ? openLink({ module: s.module_id }) : setModule(s.module_id))}
                  style={{ ['--i' as any]: Math.min(i, 8) }}
                />
              ))}
            </div>
            {hiddenNow.length > 0 && (
              <button type="button" onClick={startEdit} className="text-[12px] text-muted hover:text-ink">
                {hiddenNow.length} 张卡片已隐藏，点击管理
              </button>
            )}
          </div>
          <div className="space-y-4">
            <Panel title="后台任务" count={running}>
              {tasks.length === 0 ? (
                <div className="px-3 py-7 text-center text-[12px] text-muted">没有运行中或刚结束的任务</div>
              ) : (
                tasks.slice(0, 6).map((t) => <TaskRow key={t.id} t={t} label={label} onOpen={() => openTask(t)} />)
              )}
            </Panel>
            <RecentActivity label={label} active={active} />
          </div>
        </div>
      )}
    </ShellLayout>
  )
}
