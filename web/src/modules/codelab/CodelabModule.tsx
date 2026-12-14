import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  AlertTriangle,
  ArrowLeft,
  BookOpen,
  Check,
  Code2,
  Download,
  FileText,
  FolderGit2,
  GitBranch,
  Layers,
  Loader2,
  Map as MapIcon,
  MessageSquare,
  Plus,
  RefreshCw,
  Route,
  Send,
  Settings,
  Sparkles,
  Trash2,
  X,
} from 'lucide-react'
import { ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { initialTab, readHash, writeHash } from '../../shell/hash'
import { useRegisterCommands, useShell, type CommandItem } from '../../shell/context'
import { OPEN_REF_EVENT, useLiveEvent } from '../../shell/live'
import { useFeatures } from '../../shell/features'
import { CodeEditor } from '../../components/CodeEditor'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { AIStatusCard } from '../../components/settings/AIStatusCard'
import { Dialog, Field, SettingRow, Switch } from '../../ui/forms'
import { Card, EmptyState, MeterBar, Notice, Page, PageHeader, Pill, Tag } from '../../ui/kit'
import { Widget } from '../../workbench/HomeWidgets'
import {
  codelabApi,
  type AnalysisResult,
  type CodelabFileRead,
  type CodelabMap,
  type CodelabMark,
  type CodelabQA,
  type CodelabRepo,
  type CodelabRoute,
  type RecommendedRepo,
} from './api'

type TopTab = 'repos' | 'recommended' | 'settings'
const VALID_TABS: readonly TopTab[] = ['repos', 'recommended', 'settings']

const NAV: NavItem<TopTab>[] = [
  { id: 'repos', label: '我的仓库', icon: FolderGit2 },
  { id: 'recommended', label: '推荐清单', icon: Sparkles },
  { id: 'settings', label: '设置', icon: Settings },
]

export function CodelabModule({ active }: { active: boolean }) {
  const [tab, setTab] = useState<TopTab>(() => initialTab('codelab', VALID_TABS, 'repos'))
  const [activeRepoId, setActiveRepoId] = useState<string | null>(null)
  const [addOpen, setAddOpen] = useState(false)
  const [rev, setRev] = useState(0)

  const reload = useCallback(() => setRev((n) => n + 1), [])
  useLiveEvent((ev) => {
    if (ev.type === 'codelab.changed' || ev.type === 'reset') reload()
  })

  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'codelab' && VALID_TABS.includes(h.tab as TopTab)) {
        setActiveRepoId(null)
        setTab(h.tab as TopTab)
      }
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  useEffect(() => {
    if (active) writeHash('codelab', tab)
  }, [active, tab])

  // Links to one repo's reader (e.g. from 今日规划): {module:'codelab', ref:'repo:<id>'}.
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent<{ module: string; ref?: string }>).detail
      if (d?.module !== 'codelab' || !d.ref?.startsWith('repo:')) return
      const id = d.ref.slice('repo:'.length)
      if (!id) return
      setTab('repos')
      setActiveRepoId(id)
    }
    window.addEventListener(OPEN_REF_EVENT, on)
    return () => window.removeEventListener(OPEN_REF_EVENT, on)
  }, [])

  const commands = useMemo<CommandItem[]>(
    () =>
      NAV.map((item) => ({
        id: `codelab.page.${item.id}`,
        category: '页面跳转',
        title: item.id === 'settings' ? '源码 · 设置' : item.label,
        sub: `源码 · ${item.label}`,
        keywords: ['codelab', '源码', item.id],
        icon: item.icon,
        module: 'codelab',
        run: () => {
          setActiveRepoId(null)
          setTab(item.id)
        },
      })),
    [],
  )
  useRegisterCommands('codelab', commands)

  if (!active) return null

  return (
    <ShellLayout
      bleed={Boolean(activeRepoId)}
      actions={
        <button
          type="button"
          onClick={() => {
            setActiveRepoId(null)
            setTab('repos')
            setAddOpen(true)
          }}
          className="ui-btn ui-btn-primary w-full"
        >
          <Plus className="h-3.5 w-3.5" /> 添加源码仓库
        </button>
      }
      nav={
        <SidebarNav
          items={NAV}
          active={tab}
          onSelect={(next) => {
            setActiveRepoId(null)
            setTab(next)
          }}
        />
      }
    >
      {activeRepoId ? (
        <RepoReader repoId={activeRepoId} rev={rev} onBack={() => setActiveRepoId(null)} onReload={reload} />
      ) : (
        <>
          {tab === 'repos' && (
            <ReposOverview
              rev={rev}
              addOpen={addOpen}
              onOpenAdd={() => setAddOpen(true)}
              onCloseAdd={() => setAddOpen(false)}
              onOpen={setActiveRepoId}
              onReload={reload}
            />
          )}
          {tab === 'recommended' && (
            <RecommendedView
              onAdded={(id) => {
                reload()
                setActiveRepoId(id)
              }}
            />
          )}
          {tab === 'settings' && <CodelabSettingsView rev={rev} onReload={reload} />}
        </>
      )}
    </ShellLayout>
  )
}

// ---------------------------------------------------------------- Overview

function ReposOverview({
  rev,
  addOpen,
  onOpenAdd,
  onCloseAdd,
  onOpen,
  onReload,
}: {
  rev: number
  addOpen: boolean
  onOpenAdd: () => void
  onCloseAdd: () => void
  onOpen: (id: string) => void
  onReload: () => void
}) {
  const { notify, confirm } = useShell()
  const [repos, setRepos] = useState<CodelabRepo[] | null>(null)
  const [projects, setProjects] = useState<{ id: string; name: string; repo_url: string; local_dir: string }[]>([])
  const [remoteUrl, setRemoteUrl] = useState('')
  const [refInput, setRefInput] = useState('')
  const [subdirInput, setSubdirInput] = useState('')
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')

  useEffect(() => {
    codelabApi
      .listRepos()
      .then((r) => setRepos(r.items || []))
      .catch(() => setRepos([]))
    codelabApi
      .importableProjects()
      .then((r) => setProjects(r.items || []))
      .catch(() => {})
  }, [rev])

  const addByURL = async () => {
    if (!remoteUrl.trim()) return
    setBusy('add')
    setErr('')
    try {
      const r = await codelabApi.addRepo({
        remote_url: remoteUrl.trim(),
        ref: refInput.trim(),
        subdir: subdirInput.trim(),
        auto_clone: true,
      })
      if (r.clone_error) {
        setErr(r.clone_error)
      } else {
        setRemoteUrl('')
        setRefInput('')
        setSubdirInput('')
        onCloseAdd()
        notify('已添加源码仓库')
      }
      onReload()
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : '添加失败')
    } finally {
      setBusy('')
    }
  }

  const importProject = async (pid: string) => {
    setBusy(pid)
    try {
      const r = await codelabApi.addRepo({ project_id: pid })
      onCloseAdd()
      onReload()
      if (r.repo?.id) onOpen(r.repo.id)
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '导入失败', true)
    } finally {
      setBusy('')
    }
  }

  return (
    <Page>
      <PageHeader
        title="我的源码仓库"
        description="基于 Go AST 静态分析、调用图与 AI 导读，按目标路线系统拆解开源项目。"
        actions={
          <button type="button" onClick={onOpenAdd} className="ui-btn ui-btn-primary lg:hidden">
            <Plus className="h-3.5 w-3.5" /> 添加源码仓库
          </button>
        }
      />

      {err && (
        <Notice tone="warn" icon={AlertTriangle}>
          {err}
        </Notice>
      )}

      {repos === null ? (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3">
          {Array.from({ length: 3 }, (_, i) => (
            <div key={i} className="ui-skeleton h-44 rounded-xl" />
          ))}
        </div>
      ) : repos.length === 0 ? (
        <EmptyState
          icon={FolderGit2}
          title="还没有源码仓库"
          description="点击「添加源码仓库」克隆任意 Go 项目，或从左侧「推荐清单」一键克隆经典开源仓库。"
          action={
            <button type="button" onClick={onOpenAdd} className="ui-btn ui-btn-primary">
              <Plus className="h-3.5 w-3.5" /> 添加源码仓库
            </button>
          }
        />
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3">
          {repos.map((r) => {
            const pct = r.steps_total ? Math.round(((r.steps_done || 0) / r.steps_total) * 100) : 0
            return (
              <div key={r.id} className="ui-card flex flex-col justify-between gap-4 p-5">
                <div className="space-y-2.5">
                  <div className="flex items-start justify-between gap-2">
                    <h3 className="truncate text-[15px] font-semibold text-ink">{r.display_name}</h3>
                    <Pill tone={r.cloned ? 'ok' : 'warn'} dot>
                      {r.cloned ? '已就绪' : '未克隆'}
                    </Pill>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5 text-[12px] text-muted">
                    <Tag mono>
                      <GitBranch className="h-3 w-3" />
                      {r.ref || 'HEAD'}
                      {r.commit ? ` (${r.commit.slice(0, 7)})` : ''}
                    </Tag>
                    {r.subdir && <Tag mono>/{r.subdir}</Tag>}
                  </div>
                  <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[12px] text-muted">
                    <span>
                      路线 <strong className="font-mono tabular-nums text-ink">{r.routes_count || 0}</strong>
                    </span>
                    <span>
                      步骤{' '}
                      <strong className="font-mono tabular-nums text-ink">
                        {r.steps_done || 0}/{r.steps_total || 0}
                      </strong>
                    </span>
                    <span>
                      已读 <strong className="font-mono tabular-nums text-ink">{r.files_read || 0}</strong> 文件
                    </span>
                  </div>
                  {r.steps_total ? <MeterBar value={pct} /> : null}
                </div>

                <div className="flex items-center justify-between gap-2 border-t border-hairline-soft pt-3">
                  {!r.cloned ? (
                    <button
                      type="button"
                      disabled={busy === r.id}
                      onClick={async () => {
                        setBusy(r.id)
                        try {
                          await codelabApi.cloneRepo(r.id)
                          notify(`已克隆「${r.display_name}」`)
                          onReload()
                        } catch (e: unknown) {
                          notify(e instanceof Error ? e.message : '克隆失败', true)
                        } finally {
                          setBusy('')
                        }
                      }}
                      className="ui-btn ui-btn-sm"
                    >
                      {busy === r.id ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
                      {busy === r.id ? '克隆中…' : '克隆到本机'}
                    </button>
                  ) : (
                    <button type="button" onClick={() => onOpen(r.id)} className="ui-btn ui-btn-primary ui-btn-sm">
                      <Code2 className="h-3.5 w-3.5" /> 进入阅读
                    </button>
                  )}
                  <button
                    type="button"
                    aria-label="删除仓库"
                    title="删除仓库"
                    onClick={() =>
                      confirm({
                        title: `删除仓库「${r.display_name}」？`,
                        description: '将删除该仓库的阅读路线、行级标注与问答记录（不会删除已有本地项目目录）。',
                        confirmLabel: '删除仓库',
                        danger: true,
                        onConfirm: async () => {
                          await codelabApi.deleteRepo(r.id)
                          notify('已删除仓库')
                          onReload()
                        },
                      })
                    }
                    className="ui-icon-btn h-7 w-7 hover:text-tone-error"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            )
          })}
        </div>
      )}

      <Dialog
        open={addOpen}
        wide
        title="添加 Go 源码仓库"
        description="输入 GitHub 仓库地址浅克隆到本机，或直接从已管理的本地项目导入。"
        onClose={onCloseAdd}
        footer={
          <>
            <button type="button" onClick={onCloseAdd} className="ui-btn">
              取消
            </button>
            <button type="button" disabled={busy === 'add' || !remoteUrl.trim()} onClick={addByURL} className="ui-btn ui-btn-primary">
              {busy === 'add' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
              {busy === 'add' ? '克隆中…' : '克隆并添加'}
            </button>
          </>
        }
      >
        <Field label="Git 仓库地址">
          <input
            autoFocus
            value={remoteUrl}
            onChange={(e) => setRemoteUrl(e.target.value)}
            placeholder="https://github.com/etcd-io/raft"
            className="ui-input font-mono"
          />
        </Field>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="Tag / 分支（可选）">
            <input value={refInput} onChange={(e) => setRefInput(e.target.value)} placeholder="如 v3.5.0 或 main" className="ui-input font-mono" />
          </Field>
          <Field label="关注子目录（可选）">
            <input value={subdirInput} onChange={(e) => setSubdirInput(e.target.value)} placeholder="如 server/etcdserver" className="ui-input font-mono" />
          </Field>
        </div>
        {err && (
          <Notice tone="warn" icon={AlertTriangle}>
            {err}
          </Notice>
        )}
        {projects.length > 0 && (
          <div className="space-y-2 border-t border-hairline-soft pt-3">
            <div className="text-[12px] font-medium text-muted">或直接从本地项目导入（免克隆）：</div>
            <div className="flex flex-wrap gap-1.5">
              {projects.map((p) => (
                <button key={p.id} type="button" disabled={busy === p.id} onClick={() => importProject(p.id)} className="ui-btn ui-btn-sm">
                  {busy === p.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <Plus className="h-3 w-3" />}
                  {p.name}
                </button>
              ))}
            </div>
          </div>
        )}
      </Dialog>
    </Page>
  )
}

// ---------------------------------------------------------------- Recommended Curated List

function RecommendedView({ onAdded }: { onAdded: (id: string) => void }) {
  const { notify } = useShell()
  const [items, setItems] = useState<RecommendedRepo[] | null>(null)
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')

  useEffect(() => {
    codelabApi
      .recommended()
      .then((r) => setItems(r.items || []))
      .catch(() => setItems([]))
  }, [])

  const add = async (it: RecommendedRepo) => {
    setBusy(it.repo)
    setErr('')
    try {
      const r = await codelabApi.addRepo({
        remote_url: it.remote_url,
        display_name: it.name,
        ref: it.ref,
        subdir: it.subdir,
        auto_clone: true,
      })
      if (r.clone_error) setErr(`${it.name} 已登记但克隆失败：${r.clone_error}`)
      else if (r.repo?.id) {
        notify(`已克隆「${it.name}」`)
        onAdded(r.repo.id)
      }
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : '操作失败')
    } finally {
      setBusy('')
    }
  }

  return (
    <Page>
      <PageHeader title="推荐源码清单" description="精选高价值 Go 开源项目，标注推荐版本、关注焦点与切入文件，一键克隆开始导读。" />

      {err && (
        <Notice tone="warn" icon={AlertTriangle}>
          {err}
        </Notice>
      )}

      {items === null ? (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
          {Array.from({ length: 4 }, (_, i) => (
            <div key={i} className="ui-skeleton h-40 rounded-xl" />
          ))}
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
          {items.map((it) => (
            <div key={it.repo} className="ui-card flex flex-col justify-between gap-4 p-5">
              <div className="space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <h3 className="text-[15px] font-semibold text-ink">{it.name}</h3>
                  <span className="text-[12px] tracking-tight text-tone-warn" aria-label={`难度 ${it.difficulty} 星`}>
                    {'★'.repeat(it.difficulty)}
                  </span>
                </div>
                <div className="text-[13px] font-medium text-primary-ink">{it.focus}</div>
                <p className="text-[13px] leading-relaxed text-muted">{it.reason}</p>
              </div>
              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-hairline-soft pt-3 text-[12px] text-muted">
                <div className="flex flex-wrap items-center gap-1.5">
                  <Tag mono>{it.ref}</Tag>
                  <Tag mono>{it.start_file}</Tag>
                </div>
                <button type="button" disabled={busy === it.repo} onClick={() => add(it)} className="ui-btn ui-btn-sm">
                  {busy === it.repo ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Download className="h-3.5 w-3.5" />}
                  {busy === it.repo ? '克隆中…' : '一键克隆'}
                </button>
              </div>
            </div>
          ))}
        </div>
      )}
    </Page>
  )
}

// ---------------------------------------------------------------- 3-Pane Source Reader

function RepoReader({ repoId, rev, onBack, onReload }: { repoId: string; rev: number; onBack: () => void; onReload: () => void }) {
  const { notify } = useShell()
  const { enabled } = useFeatures()
  const [repo, setRepo] = useState<CodelabRepo | null>(null)
  const [archMap, setArchMap] = useState<CodelabMap | null>(null)
  const [routes, setRoutes] = useState<CodelabRoute[]>([])
  const [marks, setMarks] = useState<CodelabMark[]>([])
  const [qas, setQas] = useState<CodelabQA[]>([])
  const [filesRead, setFilesRead] = useState<CodelabFileRead[]>([])
  const [analysis, setAnalysis] = useState<AnalysisResult | null>(null)
  const [analyzing, setAnalyzing] = useState(false)

  const [leftTab, setLeftTab] = useState<'files' | 'pkgs' | 'types' | 'entry'>('files')
  const [rightTab, setRightTab] = useState<'route' | 'map' | 'qa' | 'quiz'>('route')

  const [curFile, setCurFile] = useState('')
  const [fileContent, setFileContent] = useState('')
  const [activeLine, setActiveLine] = useState<number | null>(null)
  const [mobilePane, setMobilePane] = useState<'files' | 'code' | 'ai'>('code')
  const [symbolInfo, setSymbolInfo] = useState<{
    name: string
    defs: { name: string; full: string; kind: string; file: string; line: number }[]
    callers: { caller: string; caller_file: string; caller_line: number; callee: string; via_interface: boolean }[]
    callees: { caller: string; caller_file: string; caller_line: number; callee: string; via_interface: boolean }[]
  } | null>(null)

  const [markDraft, setMarkDraft] = useState<{ line: number; text: string } | null>(null)
  const [goalInput, setGoalInput] = useState('')
  const [askInput, setAskInput] = useState('')
  const [aiBusy, setAiBusy] = useState('')
  const [quizQs, setQuizQs] = useState<{ question: string; key_points: string; userAnswer?: string; feedback?: string }[]>([])
  const [cardModal, setCardModal] = useState<{ title: string; text: string } | null>(null)

  const loadRepo = useCallback(() => {
    codelabApi
      .getRepo(repoId)
      .then((r) => {
        setRepo(r.repo)
        setArchMap(r.map || null)
        setRoutes(r.routes || [])
        setMarks(r.marks || [])
        setQas(r.qa || [])
        setFilesRead(r.files_read || [])
      })
      .catch(() => {})
  }, [repoId])

  useEffect(() => {
    loadRepo()
    codelabApi
      .getAnalysis(repoId)
      .then((a) => {
        if (a && Array.isArray(a.files)) {
          setAnalysis(a)
          if (!curFile && a.files.length > 0) openFile(a.files[0].path)
        }
      })
      .catch(() => {})
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [repoId, rev, loadRepo])

  const openFile = (path: string, line?: number) => {
    setCurFile(path)
    setActiveLine(line || null)
    setSymbolInfo(null)
    setMobilePane('code')
    codelabApi
      .readFile(repoId, path)
      .then((r) => {
        setFileContent(r.content)
        if (line) {
          window.setTimeout(() => {
            document.getElementById(`code-line-${line}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
          }, 80)
        }
      })
      .catch(() => setFileContent('// 无法读取文件内容'))
  }

  const readSet = useMemo(() => new Set(filesRead.map((f) => f.path)), [filesRead])
  const fileMarks = useMemo(
    () => marks.filter((m) => m.file === curFile).map((m) => ({ line: m.line, kind: m.kind, note: m.content })),
    [marks, curFile],
  )

  const runAnalysis = async () => {
    setAnalyzing(true)
    try {
      const a = await codelabApi.analyze(repoId)
      setAnalysis(a)
      if (!curFile && a.files.length > 0) openFile(a.files[0].path)
      notify(`分析完成：${a.packages.length} 包 · ${a.files.length} 文件`)
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '静态分析失败', true)
    } finally {
      setAnalyzing(false)
    }
  }

  return (
    <div className="flex h-full min-h-0 flex-col bg-page">
      {/* Top Bar */}
      <div className="flex min-h-12 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-hairline bg-canvas px-2.5 py-1.5 sm:flex-nowrap sm:gap-3 sm:px-4 sm:py-0">
        <div className="flex min-w-0 items-center gap-2 sm:gap-2.5">
          <button type="button" onClick={onBack} aria-label="返回仓库列表" title="返回" className="ui-icon-btn h-8 w-8 shrink-0">
            <ArrowLeft className="h-4 w-4" />
          </button>
          <span className="truncate text-[13.5px] font-semibold text-ink sm:text-[14px]">{repo?.display_name}</span>
          <Tag mono>{repo?.ref || 'HEAD'}</Tag>
          {analysis && (
            <span className="hidden text-[12px] text-muted md:inline">
              {analysis.packages.length} 包 · {analysis.files.length} 文件（{analysis.mode}）
            </span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1.5 sm:gap-2">
          <button type="button" disabled={analyzing} onClick={runAnalysis} className="ui-btn ui-btn-sm" title="重新静态分析">
            <RefreshCw className={`h-3.5 w-3.5 ${analyzing ? 'animate-spin' : ''}`} />
            <span className="hidden sm:inline">{analyzing ? '分析中…' : '重新静态分析'}</span>
            <span className="sm:hidden">{analyzing ? '分析中' : '分析'}</span>
          </button>
          {enabled('notes') && (
            <button
              type="button"
              onClick={async () => {
                try {
                  const r = await codelabApi.exportNote(repoId)
                  notify('已汇总导出到笔记', { link: { module: 'notes', tab: r.note_id }, actionLabel: '打开笔记' })
                } catch (e: unknown) {
                  notify(e instanceof Error ? e.message : '导出失败', true)
                }
              }}
              className="ui-btn ui-btn-primary ui-btn-sm"
              title="汇总存为笔记"
            >
              <FileText className="h-3.5 w-3.5" />
              <span className="hidden sm:inline">汇总存为笔记</span>
              <span className="sm:hidden">存笔记</span>
            </button>
          )}
        </div>
      </div>

      {/* Mobile 3-pane switcher (< lg) */}
      <div className="ui-tab-bar shrink-0 lg:hidden">
        <button type="button" data-active={mobilePane === 'files'} onClick={() => setMobilePane('files')} className="ui-tab flex-1">
          文件结构
        </button>
        <button type="button" data-active={mobilePane === 'code'} onClick={() => setMobilePane('code')} className="ui-tab flex-1">
          源码阅读
        </button>
        <button type="button" data-active={mobilePane === 'ai'} onClick={() => setMobilePane('ai')} className="ui-tab flex-1">
          AI 导读
        </button>
      </div>

      {analysis?.fallback_warning && (
        <div className="shrink-0 border-b border-hairline bg-page px-4 py-2">
          <Notice tone="warn" icon={AlertTriangle}>
            {analysis.fallback_warning}
          </Notice>
        </div>
      )}

      {/* Full-bleed 3-Pane Layout */}
      <div className="grid min-h-0 flex-1 grid-cols-1 lg:grid-cols-12">
        {/* Left: Files / Packages / Types / Entrypoints */}
        <div className={`${mobilePane === 'files' ? 'flex' : 'hidden'} min-h-0 flex-col bg-surface lg:col-span-3 lg:flex lg:border-r lg:border-hairline`}>
          <div className="ui-tab-bar shrink-0">
            {(
              [
                { id: 'files', label: '文件' },
                { id: 'pkgs', label: '包图' },
                { id: 'types', label: '类型' },
                { id: 'entry', label: '入口' },
              ] as const
            ).map((t) => (
              <button key={t.id} type="button" data-active={leftTab === t.id} onClick={() => setLeftTab(t.id)} className="ui-tab flex-1">
                {t.label}
              </button>
            ))}
          </div>
          <div className="min-h-0 flex-1 space-y-1 overflow-y-auto p-2 text-[12px]">
            {!analysis ? (
              <div className="px-3 py-10 text-center text-[12px] text-muted">点击右上角「重新静态分析」解析仓库结构</div>
            ) : leftTab === 'files' ? (
              analysis.files.map((f) => {
                const on = curFile === f.path
                return (
                  <button
                    key={f.path}
                    type="button"
                    onClick={() => openFile(f.path)}
                    className={`flex w-full items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-left transition-colors ${
                      on ? 'bg-primary-soft font-medium text-primary-ink' : 'text-body hover:bg-surface-strong/70 hover:text-ink'
                    }`}
                  >
                    <span className="truncate font-mono text-[12px]">
                      {readSet.has(f.path) ? '✓ ' : ''}
                      {f.path}
                    </span>
                    <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted-soft">{f.loc}</span>
                  </button>
                )
              })
            ) : leftTab === 'pkgs' ? (
              analysis.packages.map((p) => (
                <div key={p.import_path} className="space-y-1 rounded-lg border border-hairline-soft bg-canvas p-2.5">
                  <div className="flex items-center justify-between gap-2">
                    <span className="truncate font-mono text-[12px] font-medium text-ink">{p.rel_dir || '.'}</span>
                    {p.is_core && <Pill tone="info">核心</Pill>}
                  </div>
                  <div className="text-[11px] text-muted">
                    {p.files} 文件 · {p.loc} 行 · 被依赖 {p.inbound_deps} · {p.has_tests ? '有测试' : '无测试'}
                  </div>
                </div>
              ))
            ) : leftTab === 'types' ? (
              <>
                {analysis.types.slice(0, 60).map((t) => (
                  <button
                    key={`${t.pkg}.${t.name}`}
                    type="button"
                    onClick={() => openFile(t.file, t.line)}
                    className="w-full space-y-0.5 rounded-md px-2.5 py-1.5 text-left hover:bg-surface-strong/70"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="truncate font-mono font-medium text-ink">{t.name}</span>
                      <span className="shrink-0 text-[11px] text-muted">
                        {t.kind} · {t.ref_count}
                      </span>
                    </div>
                    {t.methods.length > 0 && <div className="truncate text-[11px] text-muted">{t.methods.slice(0, 4).join(', ')}</div>}
                  </button>
                ))}
                {analysis.impls.length > 0 && (
                  <div className="mt-2 space-y-1 border-t border-hairline pt-2">
                    <div className="ui-eyebrow px-2">接口实现</div>
                    {analysis.impls.map((im, i) => (
                      <button
                        key={i}
                        type="button"
                        onClick={() => openFile(im.concrete_file, im.concrete_line)}
                        className="w-full rounded-md px-2 py-1 text-left text-[12px] text-body hover:bg-surface-strong/70"
                      >
                        <span className="font-mono text-ink">{im.concrete_name}</span> →{' '}
                        <span className="font-mono text-primary-ink">{im.interface_name}</span>
                      </button>
                    ))}
                  </div>
                )}
              </>
            ) : (
              analysis.entrypoints.map((ep, i) => (
                <button
                  key={i}
                  type="button"
                  onClick={() => openFile(ep.file, ep.line)}
                  className="w-full space-y-0.5 rounded-md px-2.5 py-1.5 text-left hover:bg-surface-strong/70"
                >
                  <div className="flex items-center gap-1.5">
                    <Tag mono>{ep.kind}</Tag>
                    <span className="truncate font-mono font-medium text-ink">{ep.name}</span>
                  </div>
                  <div className="font-mono text-[11px] text-muted">
                    {ep.file}:{ep.line}
                  </div>
                </button>
              ))
            )}
          </div>
        </div>

        {/* Center: Read-Only Code Viewer */}
        <div className={`${mobilePane === 'code' ? 'flex' : 'hidden'} min-h-0 flex-col bg-canvas lg:col-span-5 lg:flex lg:border-r lg:border-hairline`}>
          <div className="flex h-9 shrink-0 items-center justify-between gap-2 border-b border-hairline-soft bg-surface/60 px-3">
            <span className="truncate font-mono text-[12px] text-ink">{curFile || '请选择左侧文件'}</span>
            {curFile && (
              <button
                type="button"
                onClick={async () => {
                  await codelabApi.toggleFileRead(repoId, curFile, !readSet.has(curFile))
                  loadRepo()
                }}
                className={`ui-btn ui-btn-sm h-6 px-2 text-[11px] ${readSet.has(curFile) ? 'border-tone-ok-line bg-tone-ok-soft text-tone-ok' : ''}`}
              >
                {readSet.has(curFile) ? '✓ 已读' : '标记已读'}
              </button>
            )}
          </div>

          {symbolInfo && (
            <div className="shrink-0 space-y-1.5 border-b border-hairline bg-primary-soft/40 px-3.5 py-2.5 text-[12px]">
              <div className="flex items-center justify-between">
                <span className="font-mono font-semibold text-primary-ink">符号：{symbolInfo.name}</span>
                <button type="button" aria-label="关闭符号面板" onClick={() => setSymbolInfo(null)} className="ui-icon-btn h-6 w-6">
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
              {symbolInfo.defs.length > 0 && (
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="text-muted">定义：</span>
                  {symbolInfo.defs.map((d, i) => (
                    <button key={i} type="button" onClick={() => openFile(d.file, d.line)} className="font-mono text-primary hover:underline">
                      {d.file}:{d.line}
                    </button>
                  ))}
                </div>
              )}
              {symbolInfo.callers.length > 0 && (
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="text-muted">调用方：</span>
                  {symbolInfo.callers.slice(0, 6).map((c, i) => (
                    <button
                      key={i}
                      type="button"
                      onClick={() => openFile(c.caller_file, c.caller_line)}
                      className="rounded border border-hairline bg-canvas px-1.5 py-0.5 font-mono text-[11px] text-ink hover:border-primary"
                    >
                      {c.caller}
                      {c.via_interface ? ' (iface)' : ''}
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}

          {markDraft && (
            <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-hairline bg-surface px-3 py-2 text-[12px]">
              <span className="shrink-0 font-mono text-muted">L{markDraft.line}</span>
              <input
                autoFocus
                value={markDraft.text}
                onChange={(e) => setMarkDraft({ ...markDraft, text: e.target.value })}
                onKeyDown={async (e) => {
                  if (e.key === 'Enter' && markDraft.text.trim()) {
                    await codelabApi.saveMark(repoId, { file: curFile, line: markDraft.line, content: markDraft.text.trim() })
                    setMarkDraft(null)
                    loadRepo()
                  } else if (e.key === 'Escape') {
                    setMarkDraft(null)
                  }
                }}
                placeholder="写下行级理解或疑问…"
                className="ui-input ui-input-sm min-w-[140px] flex-1"
              />
              <button
                type="button"
                onClick={async () => {
                  if (!markDraft.text.trim()) return
                  await codelabApi.saveMark(repoId, { file: curFile, line: markDraft.line, content: markDraft.text.trim() })
                  setMarkDraft(null)
                  loadRepo()
                }}
                className="ui-btn ui-btn-primary ui-btn-sm"
              >
                保存
              </button>
              <button type="button" onClick={() => setMarkDraft(null)} className="ui-btn ui-btn-sm ui-btn-ghost">
                取消
              </button>
            </div>
          )}

          <div className="min-h-0 flex-1 overflow-hidden">
            <CodeEditor
              readOnly
              value={fileContent}
              activeLine={activeLine}
              lineMarks={fileMarks}
              onLineClick={(ln) => setMarkDraft({ line: ln, text: '' })}
              onSymbolClick={(sym) => {
                codelabApi.findSymbol(repoId, sym).then(setSymbolInfo).catch(() => {})
              }}
              className="h-full rounded-none border-0"
              minHeight={360}
            />
          </div>
          <div className="shrink-0 border-t border-hairline-soft bg-surface/60 px-3 py-1.5 text-[11px] text-muted">
            点击行号添加行级笔记；双击任意标识符查看定义与调用方。
          </div>
        </div>

        {/* Right: AI Guided Reading */}
        <div className={`${mobilePane === 'ai' ? 'flex' : 'hidden'} min-h-0 flex-col bg-surface lg:col-span-4 lg:flex`}>
          <div className="ui-tab-bar shrink-0">
            {(
              [
                { id: 'route', label: '阅读路线', icon: Route },
                { id: 'map', label: '架构地图', icon: MapIcon },
                { id: 'qa', label: '边读边问', icon: MessageSquare },
                { id: 'quiz', label: '读后检验', icon: BookOpen },
              ] as const
            ).map((t) => (
              <button key={t.id} type="button" data-active={rightTab === t.id} onClick={() => setRightTab(t.id)} className="ui-tab flex-1">
                {t.label}
              </button>
            ))}
          </div>

          <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-3.5 text-[13px]">
            {rightTab === 'route' && (
              <>
                <form
                  onSubmit={async (e) => {
                    e.preventDefault()
                    if (!goalInput.trim()) return
                    setAiBusy('route')
                    try {
                      await codelabApi.genRoute(repoId, goalInput.trim())
                      setGoalInput('')
                      loadRepo()
                      onReload()
                    } catch (err: unknown) {
                      notify(err instanceof Error ? err.message : '生成路线失败', true)
                    } finally {
                      setAiBusy('')
                    }
                  }}
                  className="flex gap-2"
                >
                  <input
                    value={goalInput}
                    onChange={(e) => setGoalInput(e.target.value)}
                    placeholder="输入目标，如：搞懂 Raft 日志复制"
                    className="ui-input ui-input-sm flex-1"
                  />
                  <button type="submit" disabled={aiBusy === 'route' || !goalInput.trim()} className="ui-btn ui-btn-primary ui-btn-sm shrink-0">
                    {aiBusy === 'route' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                    {aiBusy === 'route' ? '生成中…' : '生成路线'}
                  </button>
                </form>

                {routes.length === 0 ? (
                  <div className="py-10 text-center text-[12px] text-muted">输入一个具体目标，AI 会结合静态分析生成按步骤推进的阅读路线。</div>
                ) : (
                  routes.map((rt) => {
                    const doneSet = new Set((rt.progress || []).map((p) => p.step_index))
                    return (
                      <div key={rt.id} className="ui-card space-y-2.5 p-3.5">
                        <div className="flex items-center justify-between gap-2">
                          <span className="font-semibold text-ink">
                            {rt.goal}{' '}
                            <span className="font-mono text-[12px] font-normal tabular-nums text-muted">
                              ({doneSet.size}/{rt.steps.length})
                            </span>
                          </span>
                          <button
                            type="button"
                            aria-label="删除路线"
                            onClick={() => codelabApi.deleteRoute(rt.id).then(loadRepo)}
                            className="ui-icon-btn h-6 w-6 hover:text-tone-error"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                        <div className="space-y-2">
                          {rt.steps.map((st, idx) => {
                            const isDone = doneSet.has(idx)
                            return (
                              <div key={idx} className="flex items-start gap-2">
                                <button
                                  type="button"
                                  aria-label={isDone ? '取消完成' : '标记完成'}
                                  onClick={async () => {
                                    await codelabApi.toggleProgress(rt.id, idx, !isDone)
                                    loadRepo()
                                    onReload()
                                  }}
                                  className={`mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded border ${
                                    isDone ? 'border-tone-ok-bright bg-tone-ok-bright text-white' : 'border-hairline-strong bg-canvas'
                                  }`}
                                >
                                  {isDone && <Check className="h-3 w-3" />}
                                </button>
                                <div className="min-w-0 flex-1">
                                  <button
                                    type="button"
                                    onClick={() => openFile(st.file, st.line)}
                                    className="block truncate text-left font-mono text-[12px] text-primary hover:underline"
                                  >
                                    {idx + 1}. {st.file} {st.symbol ? `· ${st.symbol}` : ''}
                                  </button>
                                  <div className="mt-0.5 text-[12px] leading-relaxed text-muted">{st.question}</div>
                                </div>
                              </div>
                            )
                          })}
                        </div>
                      </div>
                    )
                  })
                )}
              </>
            )}

            {rightTab === 'map' && (
              <div className="space-y-3">
                <button
                  type="button"
                  disabled={aiBusy === 'map'}
                  onClick={async () => {
                    setAiBusy('map')
                    try {
                      const mp = await codelabApi.genMap(repoId)
                      setArchMap(mp)
                    } catch (err: unknown) {
                      notify(err instanceof Error ? err.message : '生成架构地图失败', true)
                    } finally {
                      setAiBusy('')
                    }
                  }}
                  className="ui-btn ui-btn-primary w-full"
                >
                  {aiBusy === 'map' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
                  {aiBusy === 'map' ? 'AI 生成架构地图中…' : archMap ? '重新生成架构地图' : '生成架构地图（AI）'}
                </button>
                {archMap && (
                  <div className="space-y-3">
                    <Notice tone="info">
                      <span className="font-medium text-ink">{archMap.one_liner}</span>
                    </Notice>
                    {archMap.mermaid && (
                      <pre className="overflow-x-auto rounded-lg border border-hairline bg-canvas p-3 font-mono text-[12px] text-body">
                        {archMap.mermaid}
                      </pre>
                    )}
                    <div className="ui-card whitespace-pre-wrap p-4 text-[13px] leading-relaxed text-body">{archMap.summary_md}</div>
                  </div>
                )}
              </div>
            )}

            {rightTab === 'qa' && (
              <div className="space-y-3">
                <form
                  onSubmit={async (e) => {
                    e.preventDefault()
                    if (!askInput.trim() || !curFile) return
                    setAiBusy('ask')
                    try {
                      await codelabApi.ask(repoId, {
                        file: curFile,
                        start_line: activeLine || 1,
                        end_line: (activeLine || 1) + 40,
                        question: askInput.trim(),
                      })
                      setAskInput('')
                      loadRepo()
                    } catch (err: unknown) {
                      notify(err instanceof Error ? err.message : '提问失败', true)
                    } finally {
                      setAiBusy('')
                    }
                  }}
                  className="flex gap-2"
                >
                  <input
                    value={askInput}
                    onChange={(e) => setAskInput(e.target.value)}
                    placeholder={`针对 ${curFile || '当前文件'} 提问…`}
                    className="ui-input ui-input-sm flex-1"
                  />
                  <button type="submit" disabled={aiBusy === 'ask' || !curFile} aria-label="发送提问" className="ui-btn ui-btn-primary ui-btn-sm">
                    {aiBusy === 'ask' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
                  </button>
                </form>

                {qas.map((q) => (
                  <div key={q.id} className="ui-card space-y-2 p-3.5">
                    <div className="flex items-start justify-between gap-2">
                      <span className="font-medium text-primary-ink">{q.question}</span>
                      {enabled('practice') && (
                        <button
                          type="button"
                          onClick={() => setCardModal({ title: `${repo?.display_name} · ${q.file}`, text: `Q: ${q.question}\nA: ${q.answer}` })}
                          className="ui-btn ui-btn-sm ui-btn-ghost shrink-0"
                        >
                          <Layers className="h-3 w-3" /> 存为卡片
                        </button>
                      )}
                    </div>
                    <Tag mono>
                      {q.file}:{q.start_line}
                    </Tag>
                    <div className="whitespace-pre-wrap text-[13px] leading-relaxed text-body">{q.answer}</div>
                  </div>
                ))}
              </div>
            )}

            {rightTab === 'quiz' && (
              <div className="space-y-3">
                <button
                  type="button"
                  disabled={aiBusy === 'quiz' || !curFile}
                  onClick={async () => {
                    if (!curFile) return
                    setAiBusy('quiz')
                    try {
                      const r = await codelabApi.quiz(repoId, { file: curFile })
                      setQuizQs((r.questions || []).map((q) => ({ ...q, userAnswer: '', feedback: '' })))
                    } catch (err: unknown) {
                      notify(err instanceof Error ? err.message : '出题失败', true)
                    } finally {
                      setAiBusy('')
                    }
                  }}
                  className="ui-btn ui-btn-primary w-full max-w-full overflow-hidden"
                >
                  {aiBusy === 'quiz' && <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin" />}
                  <span className="truncate">{aiBusy === 'quiz' ? '出题中…' : `对 ${curFile || '当前文件'} 生成读后检验`}</span>
                </button>
                {quizQs.map((q, idx) => (
                  <div key={idx} className="ui-card space-y-2.5 p-3.5">
                    <div className="font-medium text-ink">
                      {idx + 1}. {q.question}
                    </div>
                    <textarea
                      rows={2}
                      value={q.userAnswer || ''}
                      onChange={(e) => setQuizQs((prev) => prev.map((x, i) => (i === idx ? { ...x, userAnswer: e.target.value } : x)))}
                      placeholder="写下你的回答…"
                      className="ui-textarea text-[13px]"
                    />
                    <div className="flex items-center gap-2">
                      <button
                        type="button"
                        onClick={async () => {
                          const r = await codelabApi.quiz(repoId, { file: curFile, question: q.question, user_answer: q.userAnswer || '' })
                          setQuizQs((prev) => prev.map((x, i) => (i === idx ? { ...x, feedback: r.feedback || '' } : x)))
                        }}
                        className="ui-btn ui-btn-sm"
                      >
                        提交点评
                      </button>
                      {enabled('practice') && (
                        <button
                          type="button"
                          onClick={() =>
                            setCardModal({
                              title: `${repo?.display_name} 检验`,
                              text: `问题：${q.question}\n要点：${q.key_points}\n点评：${q.feedback || ''}`,
                            })
                          }
                          className="ui-btn ui-btn-sm ui-btn-ghost"
                        >
                          <Layers className="h-3 w-3" /> 存为知识卡片
                        </button>
                      )}
                    </div>
                    {q.feedback && (
                      <div className="whitespace-pre-wrap rounded-lg border border-hairline-soft bg-surface p-3 text-[13px] leading-relaxed text-body">
                        {q.feedback}
                      </div>
                    )}
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      </div>

      {cardModal && (
        <GenerateCardsModal
          open
          onClose={() => setCardModal(null)}
          title={cardModal.title}
          text={cardModal.text}
          sourceKind="codelab"
          sourceId={repoId}
        />
      )}
    </div>
  )
}

// ---------------------------------------------------------------- Settings

function CodelabSettingsView({ rev, onReload }: { rev: number; onReload: () => void }) {
  const { notify } = useShell()
  const [depth, setDepth] = useState(3)
  const [autoMap, setAutoMap] = useState(false)
  const [cloneRoot, setCloneRoot] = useState('')
  const [effective, setEffective] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    codelabApi
      .getSettings()
      .then((r) => {
        setDepth(r.settings.call_graph_depth)
        setAutoMap(r.settings.auto_gen_map)
        setCloneRoot(r.local.clone_root || '')
        setEffective(r.effective_clone_dir || '')
      })
      .catch(() => {})
  }, [rev])

  const save = async () => {
    setSaving(true)
    try {
      await codelabApi.saveSettings({ settings: { call_graph_depth: depth, auto_gen_map: autoMap }, local: { clone_root: cloneRoot } })
      notify('已保存源码阅读设置')
      onReload()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '保存失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Page>
      <PageHeader
        title="源码阅读设置"
        description="配置调用图默认深度与本机克隆存储目录。"
        actions={
          <button type="button" disabled={saving} onClick={save} className="ui-btn ui-btn-primary">
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存设置
          </button>
        }
      />

      <div className="max-w-2xl space-y-4">
        <AIStatusCard />
        <Card title="阅读设置" description="多端同步">
          <div className="space-y-4">
            <Field label="默认调用图展开深度">
              <input
                type="number"
                min={1}
                max={6}
                value={depth}
                onChange={(e) => setDepth(Number(e.target.value))}
                className="ui-input w-32"
              />
            </Field>
            <div className="border-t border-hairline-soft">
              <SettingRow title="分析完成后提示生成架构地图" description="静态分析完成后自动提示一键生成 AI 架构地图">
                <Switch label="分析完成后提示生成架构地图" checked={autoMap} onChange={setAutoMap} />
              </SettingRow>
            </div>
          </div>
        </Card>

        <Card title="本机克隆根目录" description="仅在本机生效，不参与多端同步">
          <Field label="目录路径" hint={`当前生效：${effective || '默认缓存目录'}`}>
            <input value={cloneRoot} onChange={(e) => setCloneRoot(e.target.value)} placeholder={effective} className="ui-input font-mono" />
          </Field>
        </Card>
      </div>
    </Page>
  )
}

// ---------------------------------------------------------------- Workbench Widget

export function CodelabReadingWidget({ active = true }: { active?: boolean }) {
  const [repos, setRepos] = useState<CodelabRepo[] | null>(null)
  const load = useCallback(() => {
    if (!active) return
    codelabApi
      .listRepos()
      .then((r) => setRepos(r.items || []))
      .catch(() => setRepos([]))
  }, [active])
  useEffect(load, [load])
  useLiveEvent((ev) => {
    if (ev.type === 'codelab.changed' || ev.type === 'reset') load()
  })

  return (
    <Widget
      title="源码阅读"
      icon={FolderGit2}
      iconTone="text-tone-info bg-tone-info-soft border-tone-info-line"
      href="#codelab/repos"
      linkLabel="打开源码"
      meta={repos && <span className="font-mono text-[11px] font-normal tabular-nums text-muted">{repos.length} 个仓库</span>}
    >
      <div className="flex-1 p-4">
        {repos === null ? (
          <div className="space-y-2">
            <div className="ui-skeleton h-10" />
            <div className="ui-skeleton h-10" />
          </div>
        ) : repos.length === 0 ? (
          <div className="py-5 text-center text-[12px] text-muted">暂无阅读仓库，去推荐清单挑一个开始吧</div>
        ) : (
          <div className="space-y-2.5">
            {repos.slice(0, 3).map((r) => {
              const pct = r.steps_total ? Math.round(((r.steps_done || 0) / r.steps_total) * 100) : 0
              return (
                <a
                  key={r.id}
                  href="#codelab/repos"
                  className="block rounded-lg border border-hairline-soft bg-surface px-3 py-2.5 transition-colors hover:border-hairline-strong"
                >
                  <div className="flex items-center justify-between gap-2 text-[13px]">
                    <span className="truncate font-medium text-ink">{r.display_name}</span>
                    <span className="shrink-0 font-mono text-[11px] tabular-nums text-muted">
                      {r.steps_total ? `${r.steps_done || 0}/${r.steps_total} 步` : `${r.files_read || 0} 文件`}
                    </span>
                  </div>
                  {r.steps_total ? (
                    <div className="mt-2">
                      <MeterBar value={pct} />
                    </div>
                  ) : null}
                </a>
              )
            })}
          </div>
        )}
      </div>
    </Widget>
  )
}
