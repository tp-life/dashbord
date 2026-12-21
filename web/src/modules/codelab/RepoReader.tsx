import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowLeft,
  ChevronLeft,
  ChevronRight,
  BookOpen,
  Check,
  GitBranch,
  FileText,
  Info,
  Layers,
  Loader2,
  Map as MapIcon,
  MessageSquare,
  Pencil,
  RefreshCw,
  Route,
  Send,
  Sparkles,
  StickyNote,
  Trash2,
} from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { CodeEditor } from '../../components/CodeEditor'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { Markdown } from '../../components/Markdown'
import { languageOfPath, type TokenKind, type TokenKinds } from '../../components/highlightLines'
import { MermaidFigure } from '@workbench-modules/notes/diagram/MermaidFigure'
import { MOD_LABEL } from '../../ui/platform'
import { Notice, Pill, Tag } from '../../ui/kit'
import { CodeNav, type CodePos } from './CodeNav'
import { FileTree } from './FileTree'
import { PeekPanel } from './PeekPanel'
import { QuizPanel } from './QuizPanel'
import { SearchPanel } from './SearchPanel'
import { SymbolPanel } from './SymbolPanel'
import { TSToolsBar, useTSTools } from './TSToolsBar'
import { VersionDialog } from './VersionDialog'
import {
  codelabApi,
  type AnalysisResult,
  type CodelabFileRead,
  type CodelabMap,
  type CodelabMark,
  type CodelabQA,
  type CodelabQuiz,
  type CodelabRepo,
  type CodelabRoute,
  type SymbolLookup,
} from './api'

const isGo = (path: string) => /\.go$/i.test(path)
/** Answered by the TypeScript component, once it is installed. */
const isTS = (path: string) => /\.([mc]?[jt]s|[jt]sx)$/i.test(path)

// The last opened file is remembered per device only: it is a view state, not reading progress.
const LAST_FILE_KEY = 'dashbord:codelab-last-file'
function lastFiles(): Record<string, string> {
  try {
    return JSON.parse(localStorage.getItem(LAST_FILE_KEY) || '{}') || {}
  } catch {
    return {}
  }
}
const lastFile = (repoId: string): string => lastFiles()[repoId] || ''
function saveLastFile(repoId: string, path: string) {
  try {
    localStorage.setItem(LAST_FILE_KEY, JSON.stringify({ ...lastFiles(), [repoId]: path }))
  } catch {
    // ignore
  }
}

const MARK_KINDS = [
  { id: 'note', label: '笔记' },
  { id: 'question', label: '疑问' },
  { id: 'important', label: '重点' },
] as const
const markLabel = (kind: string) => MARK_KINDS.find((k) => k.id === kind)?.label || '笔记'

/** Commits are stored as short SHAs whose length can differ between devices. */
const sameVersion = (a: string, b: string) => !a || !b || a.startsWith(b) || b.startsWith(a)

export function RepoReader({
  repoId,
  start,
  rev,
  onBack,
  onReload,
}: {
  repoId: string
  /** Where to open the code; default: where reading stopped on this device. */
  start?: { file: string; line?: number }
  rev: number
  onBack: () => void
  onReload: () => void
}) {
  const { notify, confirm } = useShell()
  const { enabled } = useFeatures()
  const [repo, setRepo] = useState<CodelabRepo | null>(null)
  const [archMap, setArchMap] = useState<CodelabMap | null>(null)
  const [routes, setRoutes] = useState<CodelabRoute[]>([])
  const [marks, setMarks] = useState<CodelabMark[]>([])
  const [qas, setQas] = useState<CodelabQA[]>([])
  const [filesRead, setFilesRead] = useState<CodelabFileRead[]>([])
  const [analysis, setAnalysis] = useState<AnalysisResult | null>(null)
  const [analyzing, setAnalyzing] = useState(false)

  const [leftTab, setLeftTab] = useState<'files' | 'search' | 'pkgs' | 'types' | 'entry'>('files')
  const [rightTab, setRightTab] = useState<'route' | 'map' | 'marks' | 'qa' | 'quiz'>('route')

  const [curFile, setCurFile] = useState('')
  const [fileContent, setFileContent] = useState('')
  const curFileRef = useRef('')
  /** Lines the next question is about; null = the whole file. */
  const [range, setRange] = useState<{ from: number; to: number } | null>(null)
  const [mobilePane, setMobilePane] = useState<'files' | 'code' | 'ai'>('code')
  const [symbolInfo, setSymbolInfo] = useState<SymbolLookup | null>(null)
  const [tree, setTree] = useState<string[]>([])
  const [tokens, setTokens] = useState<TokenKinds | null>(null)
  const [peek, setPeek] = useState<CodePos | null>(null)
  // Places visited, for going back after following a definition.
  const trail = useRef<{ at: number; items: { path: string; line?: number }[] }>({ at: -1, items: [] })
  const [canGo, setCanGo] = useState({ back: false, forward: false })
  const [quizzes, setQuizzes] = useState<CodelabQuiz[]>([])
  const [switchable, setSwitchable] = useState(false)
  const [versionOpen, setVersionOpen] = useState(false)
  /** Markdown files open rendered, unless a line was asked for. */
  const [rendered, setRendered] = useState(true)
  const [offerMap, setOfferMap] = useState(false) // setting 分析完成后提示生成架构地图

  const [markDraft, setMarkDraft] = useState<{ id?: string; line: number; kind: string; text: string } | null>(null)
  const [stepNote, setStepNote] = useState<{ route: string; step: number; text: string } | null>(null)
  const [goalInput, setGoalInput] = useState('')
  const [askInput, setAskInput] = useState('')
  const [aiBusy, setAiBusy] = useState('')
  const [cardModal, setCardModal] = useState<{ title: string; text: string } | null>(null)

  const startFile = useRef('') // entry file of a recommended repository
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
        startFile.current = r.start_file || ''
        setQuizzes(r.quizzes || [])
        setSwitchable(r.switchable)
      })
      .catch(() => {})
  }, [repoId])
  useEffect(loadRepo, [loadRepo, rev])
  useEffect(() => {
    codelabApi
      .getSettings()
      .then((r) => setOfferMap(r.settings.auto_gen_map))
      .catch(() => {})
  }, [])

  const fileSeq = useRef(0) // a slow response must not replace a file opened later
  const openFile = useCallback(
    (path: string, line?: number, opts?: { replay?: boolean }) => {
      const mine = ++fileSeq.current
      const tr = trail.current
      if (!opts?.replay) {
        const now = tr.items[tr.at]
        if (now?.path !== path || (line && now.line !== line)) {
          tr.items = [...tr.items.slice(0, tr.at + 1), { path, line }].slice(-100)
          tr.at = tr.items.length - 1
        }
      }
      setCanGo({ back: tr.at > 0, forward: tr.at < tr.items.length - 1 })
      if (path !== curFileRef.current) setTokens(null)
      curFileRef.current = path
      saveLastFile(repoId, path)
      setCurFile(path)
      setRange(line ? { from: line, to: line } : null)
      setSymbolInfo(null)
      setMarkDraft(null)
      setRendered(!line)
      setMobilePane('code')
      codelabApi
        .readFile(repoId, path)
        .then((r) => {
          if (mine !== fileSeq.current) return
          setFileContent(r.content)
          if (line) {
            window.setTimeout(() => {
              document.getElementById(`code-line-${line}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
            }, 80)
          }
        })
        .catch(() => {
          if (mine === fileSeq.current) setFileContent('// 无法读取文件内容')
        })
    },
    [repoId],
  )

  // The analysis is large: load it once per version, not on every note or finished step.
  const version = repo ? `${repo.commit}|${repo.subdir}|${repo.cloned}` : ''
  useEffect(() => {
    if (!version) return
    let stale = false
    const listed = codelabApi
      .tree(repoId)
      .then((t) => {
        const paths = t.files.map((f) => f.path)
        if (!stale) setTree(paths)
        return paths
      })
      .catch((): string[] => [])
    codelabApi
      .getAnalysis(repoId)
      .then((a) => {
        if (stale || !Array.isArray(a.files)) return
        setAnalysis(a)
        const has = (p?: string) => Boolean(p && a.files.some((f) => f.path === p))
        if (!curFileRef.current && start && has(start.file)) {
          openFile(start.file, start.line)
          return
        }
        // The open or remembered file may be outside the analysis (README, tests): reading it still works.
        const first = curFileRef.current || lastFile(repoId) || [startFile.current].find(has) || a.files[0]?.path
        if (first) {
          openFile(first)
          return
        }
        // Not a Go repository: start with the README.
        void listed.then((paths) => {
          const p = paths.find((x) => /^readme(\.\w+)?$/i.test(x)) || paths.find(isTS) || paths[0]
          if (p && !stale && !curFileRef.current) openFile(p)
        })
      })
      .catch(() => {})
    return () => {
      stale = true
    }
    // `start` only matters for the first load of this reader.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [repoId, version, openFile])

  const { tools: tsTools, install: installTS } = useTSTools(isTS(curFile))
  const navigable = isGo(curFile) || (isTS(curFile) && Boolean(tsTools?.installed))
  useEffect(() => {
    if (!navigable || !fileContent) return
    let stale = false
    codelabApi
      .navTokens(repoId, curFile)
      .then((t) => {
        if (!stale) setTokens(new Map(t.tokens.map((x) => [`${x.l}:${x.c}`, x.k as TokenKind])))
      })
      .catch(() => {}) // the colours stay approximate
    return () => {
      stale = true
    }
  }, [repoId, curFile, fileContent, navigable])

  const commit = repo?.commit || ''
  const markedFiles = useMemo(() => new Set(marks.map((m) => m.file)), [marks])
  const locOf = useMemo(() => new Map((analysis?.files || []).map((f) => [f.path, f.loc])), [analysis])
  const readSet = useMemo(() => new Set(filesRead.map((f) => f.path)), [filesRead])
  const fileMarks = useMemo(
    () => marks.filter((m) => m.file === curFile).map((m) => ({
      line: m.line,
      kind: [m.kind === 'note' ? '' : markLabel(m.kind), sameVersion(m.commit, commit) ? '' : '旧版本'].filter(Boolean).join(' · '),
      note: m.content,
    })),
    [marks, curFile, commit],
  )

  // The innermost function or type around the selected lines, which the question will include.
  const scope = useMemo(() => {
    if (!range) return null
    const around = (analysis?.symbols || []).filter((s) => s.file === curFile && s.line <= range.from && s.end_line >= range.from)
    return around.sort((a, b) => a.end_line - a.line - (b.end_line - b.line))[0] || null
  }, [range, analysis, curFile])
  const rangeText = range ? (range.from === range.to ? `第 ${range.from} 行` : `第 ${range.from}–${range.to} 行`) : ''

  /** Runs a small change and reloads; failures are shown instead of getting lost. */
  const change = async (fn: () => Promise<unknown>, fail: string): Promise<boolean> => {
    try {
      await fn()
      loadRepo()
      return true
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : fail, true)
      return false
    }
  }
  const saveMark = async () => {
    const d = markDraft
    if (!d?.text.trim()) return
    const ok = await change(() => codelabApi.saveMark(repoId, { id: d.id, file: curFile, line: d.line, kind: d.kind, content: d.text.trim() }), '保存笔记失败')
    if (ok) setMarkDraft(null)
  }
  const saveStepNote = async () => {
    const n = stepNote
    if (!n) return
    if (await change(() => codelabApi.toggleProgress(n.route, n.step, true, n.text.trim()), '保存心得失败')) setStepNote(null)
  }
  const lookup = (name: string) => {
    codelabApi
      .findSymbol(repoId, name)
      .then(setSymbolInfo)
      .catch((e: unknown) => notify(e instanceof Error ? e.message : '查询符号失败', true))
  }
  const generateMap = async () => {
    setRightTab('map')
    setAiBusy('map')
    try {
      setArchMap(await codelabApi.genMap(repoId))
    } catch (err: unknown) {
      notify(err instanceof Error ? err.message : '生成架构地图失败', true)
    } finally {
      setAiBusy('')
    }
  }
  /** Follows a definition or use; going back returns to the line it was followed from. */
  const jump = useCallback(
    (from: CodePos | null, path: string, line: number) => {
      const here = trail.current.items[trail.current.at]
      if (from && here?.path === from.file) here.line = from.line
      openFile(path, line)
    },
    [openFile],
  )
  const go = useCallback(
    (step: number) => {
      const tr = trail.current
      const to = tr.items[tr.at + step]
      if (!to) return
      tr.at += step
      openFile(to.path, to.line, { replay: true })
    },
    [openFile],
  )
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight')) return
      if ((e.target as HTMLElement).closest?.('input, textarea, select, [contenteditable="true"]')) return
      e.preventDefault()
      go(e.key === 'ArrowLeft' ? -1 : 1)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [go])
  /** Links in a README are relative to its directory. */
  const openRelative = (href: string) => {
    const parts = curFile.split('/').slice(0, -1)
    for (const seg of decodeURIComponent(href.split(/[?#]/)[0]).split('/')) {
      if (seg === '..') parts.pop()
      else if (seg && seg !== '.') parts.push(seg)
    }
    const path = parts.join('/')
    if (tree.includes(path)) openFile(path)
    else notify('仓库里没有可以打开的对应文件', true)
  }
  const isMarkdown = /\.(md|markdown)$/i.test(curFile)
  const showRendered = isMarkdown && rendered

  const runAnalysis = async () => {
    setAnalyzing(true)
    try {
      const a = await codelabApi.analyze(repoId)
      setAnalysis(a)
      if (!curFileRef.current && a.files.length > 0) openFile(a.files[0].path)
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
          <button type="button" onClick={() => setVersionOpen(true)} title="版本与阅读范围" className="ui-btn ui-btn-sm min-w-0 font-mono">
            <GitBranch className="h-3 w-3 shrink-0" />
            <span className="max-w-[140px] truncate">
              {repo?.ref || 'HEAD'}
              {repo?.subdir ? ` · ${repo.subdir}` : ''}
            </span>
          </button>
          {analysis && (
            <span className="hidden text-[12px] text-muted md:inline">
              {analysis.packages.length > 0 ? `${analysis.packages.length} 包 · ${analysis.files.length} 文件` : `${tree.length} 文件`}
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
          <Notice tone="info" icon={Info}>
            {analysis.fallback_warning}
          </Notice>
        </div>
      )}

      {offerMap && analysis && repo && !(archMap && sameVersion(archMap.commit, commit)) && rightTab !== 'map' && (
        <div className="shrink-0 border-b border-hairline bg-page px-4 py-2">
          <Notice
            tone="info"
            icon={MapIcon}
            action={
              <div className="flex items-center gap-2">
                <button type="button" onClick={() => setOfferMap(false)} className="ui-btn ui-btn-sm ui-btn-ghost">
                  暂不
                </button>
                <button type="button" disabled={aiBusy !== ''} onClick={() => void generateMap()} className="ui-btn ui-btn-sm">
                  生成架构地图
                </button>
              </div>
            }
          >
            仓库已分析完成，可以让 AI 画一张架构地图，先看清整体再读细节。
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
                { id: 'search', label: '搜索' },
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
            {leftTab === 'files' && tree.length > 0 ? (
              <FileTree files={tree} current={curFile} subdir={repo?.subdir || ''} loc={locOf} read={readSet} marked={markedFiles} onOpen={openFile} />
            ) : leftTab === 'search' ? (
              <SearchPanel repoId={repoId} onOpen={openFile} />
            ) : !analysis || leftTab === 'files' ? (
              <div className="px-3 py-10 text-center text-[12px] text-muted">点击右上角「重新静态分析」解析仓库结构</div>
            ) : analysis.packages.length === 0 ? (
              <div className="px-3 py-10 text-center text-[12px] text-muted">包图、类型和入口目前只支持 Go 仓库</div>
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
        <div className={`${mobilePane === 'code' ? 'flex' : 'hidden'} min-h-0 flex-col bg-canvas ${peek ? 'lg:col-span-9' : 'lg:col-span-5 lg:border-r lg:border-hairline'} lg:flex`}>
          <div className="flex h-9 shrink-0 items-center justify-between gap-2 border-b border-hairline-soft bg-surface/60 px-3">
            <div className="flex shrink-0 items-center">
              <button type="button" disabled={!canGo.back} onClick={() => go(-1)} aria-label="后退" title="后退（Alt+←）" className="ui-icon-btn h-6 w-6 disabled:opacity-35">
                <ChevronLeft className="h-3.5 w-3.5" />
              </button>
              <button type="button" disabled={!canGo.forward} onClick={() => go(1)} aria-label="前进" title="前进（Alt+→）" className="ui-icon-btn h-6 w-6 disabled:opacity-35">
                <ChevronRight className="h-3.5 w-3.5" />
              </button>
            </div>
            <span className="mr-auto truncate font-mono text-[12px] text-ink" title={curFile}>
              {curFile || '请选择左侧文件'}
            </span>
            {isMarkdown && (
              <button type="button" onClick={() => setRendered((v) => !v)} className="ui-btn ui-btn-sm ml-auto h-6 px-2 text-[11px]">
                {showRendered ? '看源文' : '看排版'}
              </button>
            )}
            {curFile && (
              <button
                type="button"
                onClick={() => void change(() => codelabApi.toggleFileRead(repoId, curFile, !readSet.has(curFile)), '标记失败')}
                className={`ui-btn ui-btn-sm h-6 px-2 text-[11px] ${readSet.has(curFile) ? 'border-tone-ok-line bg-tone-ok-soft text-tone-ok' : ''}`}
              >
                {readSet.has(curFile) ? '✓ 已读' : '标记已读'}
              </button>
            )}
          </div>

          {isTS(curFile) && <TSToolsBar tools={tsTools} onInstall={installTS} />}

          {symbolInfo && (
            <SymbolPanel repoId={repoId} info={symbolInfo} analysis={analysis} onOpen={openFile} onLookup={lookup} onClose={() => setSymbolInfo(null)} />
          )}

          {markDraft && (
            <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-hairline bg-surface px-3 py-2 text-[12px]">
              <span className="shrink-0 font-mono text-muted">L{markDraft.line}</span>
              <select
                value={markDraft.kind}
                onChange={(e) => setMarkDraft({ ...markDraft, kind: e.target.value })}
                aria-label="笔记类型"
                className="ui-input ui-input-sm w-20 shrink-0"
              >
                {MARK_KINDS.map((k) => (
                  <option key={k.id} value={k.id}>
                    {k.label}
                  </option>
                ))}
              </select>
              <input
                autoFocus
                value={markDraft.text}
                onChange={(e) => setMarkDraft({ ...markDraft, text: e.target.value })}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !e.nativeEvent.isComposing) void saveMark()
                  else if (e.key === 'Escape') setMarkDraft(null)
                }}
                placeholder="写下行级理解或疑问…"
                className="ui-input ui-input-sm min-w-[140px] flex-1"
              />
              <button type="button" disabled={!markDraft.text.trim()} onClick={() => void saveMark()} className="ui-btn ui-btn-primary ui-btn-sm">
                保存
              </button>
              <button type="button" onClick={() => setMarkDraft(null)} className="ui-btn ui-btn-sm ui-btn-ghost">
                取消
              </button>
            </div>
          )}

          <div className="min-h-0 flex-1 overflow-hidden">
            {showRendered ? (
              <div className="h-full overflow-y-auto p-5">
                <Markdown text={fileContent} compact={false} onRelativeLink={openRelative} />
              </div>
            ) : (
            <CodeNav repoId={repoId} file={curFile} enabled={navigable} onJump={jump} onReferences={setPeek} notify={notify}>
            <CodeEditor
              readOnly
              language={languageOfPath(curFile)}
              tokenKinds={tokens}
              value={fileContent}
              activeRange={range}
              onSelectLines={(from, to) => setRange({ from, to })}
              lineMarks={fileMarks}
              onLineClick={(ln) => {
                setRange({ from: ln, to: ln })
                setMarkDraft({ line: ln, kind: 'note', text: '' })
              }}
              onSymbolClick={isGo(curFile) ? lookup : undefined}
              className="h-full rounded-none border-0"
              minHeight={0}
            />
            </CodeNav>
            )}
          </div>
          {peek && (
            <PeekPanel
              repoId={repoId}
              pos={peek}
              onOpen={(l) => jump(peek, l.file, l.line)}
              onClose={() => setPeek(null)}
            />
          )}
          <div className="shrink-0 border-t border-hairline-soft bg-surface/60 px-3 py-1.5 text-[11px] text-muted">
            {navigable ? `${MOD_LABEL}+点击跳到定义，在定义处点击列出引用。` : ''}
            {isGo(curFile) ? '双击看调用链。' : ''}点击行号写笔记；选中代码后提问，只针对选中的部分。
          </div>
        </div>

        {/* Right: AI Guided Reading; the references panel borrows its space while it is open. */}
        <div className={`${mobilePane === 'ai' ? 'flex' : 'hidden'} min-h-0 flex-col bg-surface lg:col-span-4 ${peek ? 'lg:hidden' : 'lg:flex'}`}>
          <div className="ui-tab-bar shrink-0">
            {(
              [
                { id: 'route', label: '路线', icon: Route },
                { id: 'map', label: '地图', icon: MapIcon },
                { id: 'marks', label: '笔记', icon: StickyNote },
                { id: 'qa', label: '提问', icon: MessageSquare },
                { id: 'quiz', label: '检验', icon: BookOpen },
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
                    const done = new Map((rt.progress || []).map((p) => [p.step_index, p]))
                    const left = rt.steps.reduce((n, st, i) => n + (done.has(i) ? 0 : st.est_min || 0), 0)
                    return (
                      <div key={rt.id} className="ui-card space-y-2.5 p-3.5">
                        <div className="flex items-center justify-between gap-2">
                          <span className="font-semibold text-ink">
                            {rt.goal}{' '}
                            <span className="font-mono text-[12px] font-normal tabular-nums text-muted">
                              ({done.size}/{rt.steps.length}){left > 0 ? ` 还需约 ${left} 分钟` : ''}
                            </span>
                          </span>
                          <button
                            type="button"
                            aria-label="删除路线"
                            onClick={() =>
                              confirm({
                                title: `删除路线「${rt.goal}」？`,
                                description: '路线和它的完成进度会一起删除。',
                                confirmLabel: '删除路线',
                                danger: true,
                                onConfirm: async () => {
                                  await codelabApi.deleteRoute(rt.id)
                                  loadRepo()
                                },
                              })
                            }
                            className="ui-icon-btn h-6 w-6 hover:text-tone-error"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                        <div className="space-y-2">
                          {rt.steps.map((st, idx) => {
                            const isDone = done.has(idx)
                            const notes = done.get(idx)?.notes || ''
                            const editing = stepNote?.route === rt.id && stepNote.step === idx
                            return (
                              <div key={idx} className="flex items-start gap-2">
                                <button
                                  type="button"
                                  aria-label={isDone ? '取消完成' : '标记完成'}
                                  onClick={() => {
                                    const toggle = async () => {
                                      if (await change(() => codelabApi.toggleProgress(rt.id, idx, !isDone), '保存进度失败')) onReload()
                                    }
                                    if (isDone && notes)
                                      confirm({ title: '取消完成这一步？', description: '这一步写的心得会一起删除。', confirmLabel: '取消完成', danger: true, onConfirm: toggle })
                                    else void toggle()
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
                                  <div className="mt-0.5 text-[12px] leading-relaxed text-muted">
                                    {st.question}
                                    {st.est_min > 0 && !isDone && <span className="text-muted-soft"> · 约 {st.est_min} 分钟</span>}
                                  </div>
                                  {editing ? (
                                    <div className="mt-1.5 space-y-1.5">
                                      <textarea
                                        autoFocus
                                        rows={2}
                                        value={stepNote.text}
                                        aria-label="这一步的心得"
                                        onChange={(e) => setStepNote({ ...stepNote, text: e.target.value })}
                                        className="ui-textarea text-[12px]"
                                      />
                                      <div className="flex gap-1.5">
                                        <button type="button" onClick={() => void saveStepNote()} className="ui-btn ui-btn-sm ui-btn-primary">
                                          保存
                                        </button>
                                        <button type="button" onClick={() => setStepNote(null)} className="ui-btn ui-btn-sm ui-btn-ghost">
                                          取消
                                        </button>
                                      </div>
                                    </div>
                                  ) : (
                                    isDone && (
                                      <button
                                        type="button"
                                        onClick={() => setStepNote({ route: rt.id, step: idx, text: notes })}
                                        className={`mt-1 block text-left text-[12px] ${notes ? 'whitespace-pre-wrap text-body hover:text-ink' : 'text-primary hover:underline'}`}
                                      >
                                        {notes || '写心得'}
                                      </button>
                                    )
                                  )}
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
                  onClick={() => void generateMap()}
                  className="ui-btn ui-btn-primary w-full"
                >
                  {aiBusy === 'map' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
                  {aiBusy === 'map' ? 'AI 生成架构地图中…' : archMap ? '重新生成架构地图' : '生成架构地图（AI）'}
                </button>
                {archMap && (
                  <div className="space-y-3">
                    {!sameVersion(archMap.commit, commit) && <Notice>这张地图是按旧版本 {archMap.commit} 生成的，可能与当前代码不符。</Notice>}
                    <Notice tone="info">
                      <span className="font-medium text-ink">{archMap.one_liner}</span>
                    </Notice>
                    {archMap.mermaid && (
                      <MermaidFigure code={archMap.mermaid} title="架构地图" />
                    )}
                    <div className="ui-card p-4">
                      <Markdown text={archMap.summary_md} />
                    </div>
                  </div>
                )}
              </div>
            )}

            {rightTab === 'marks' && (
              <div className="space-y-2">
                {marks.length === 0 && <div className="py-10 text-center text-[12px] text-muted">点击代码左侧的行号，写下理解、疑问或重点。</div>}
                {marks.map((m) => (
                  <div key={m.id} className="ui-card space-y-1.5 p-3">
                    <div className="flex items-center gap-1.5">
                      <Pill tone={m.kind === 'question' ? 'warn' : m.kind === 'important' ? 'error' : 'neutral'}>{markLabel(m.kind)}</Pill>
                      <button type="button" onClick={() => openFile(m.file, m.line)} className="min-w-0 flex-1 truncate text-left font-mono text-[12px] text-primary hover:underline">
                        {m.file}:{m.line}
                      </button>
                      <button
                        type="button"
                        aria-label="编辑笔记"
                        onClick={() => {
                          openFile(m.file, m.line)
                          setMarkDraft({ id: m.id, line: m.line, kind: m.kind, text: m.content })
                        }}
                        className="ui-icon-btn h-6 w-6"
                      >
                        <Pencil className="h-3.5 w-3.5" />
                      </button>
                      <button
                        type="button"
                        aria-label="删除笔记"
                        onClick={() =>
                          confirm({
                            title: '删除这条笔记？',
                            description: m.content,
                            confirmLabel: '删除笔记',
                            danger: true,
                            onConfirm: async () => {
                              await change(() => codelabApi.deleteMark(m.id), '删除失败')
                            },
                          })
                        }
                        className="ui-icon-btn h-6 w-6 hover:text-tone-error"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                    <div className="whitespace-pre-wrap leading-relaxed text-body">{m.content}</div>
                    {!sameVersion(m.commit, commit) && <div className="text-[12px] text-muted">写于旧版本 {m.commit}，行号可能已变化</div>}
                  </div>
                ))}
              </div>
            )}

            {rightTab === 'qa' && (
              <div className="space-y-3">
                {curFile && (
                  <div className="flex flex-wrap items-center gap-1.5 text-[12px] text-muted">
                    <span>提问范围：</span>
                    <Tag mono>{range ? `${rangeText}${scope ? ` · ${scope.full}` : ''}` : '整个文件'}</Tag>
                    {range && (
                      <button type="button" onClick={() => setRange(null)} className="text-primary hover:underline">
                        改为整个文件
                      </button>
                    )}
                  </div>
                )}
                <form
                  onSubmit={async (e) => {
                    e.preventDefault()
                    if (!askInput.trim() || !curFile) return
                    setAiBusy('ask')
                    try {
                      await codelabApi.ask(repoId, {
                        file: curFile,
                        start_line: range?.from || 0,
                        end_line: range?.to || 0,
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
                      <span className="min-w-0 flex-1 font-medium text-primary-ink">{q.question}</span>
                      {enabled('practice') && (
                        <button
                          type="button"
                          onClick={() => setCardModal({ title: `${repo?.display_name} · ${q.file}`, text: `Q: ${q.question}\nA: ${q.answer}` })}
                          className="ui-btn ui-btn-sm ui-btn-ghost shrink-0"
                        >
                          <Layers className="h-3 w-3" /> 存为卡片
                        </button>
                      )}
                      <button
                        type="button"
                        aria-label="删除这条问答"
                        onClick={() =>
                          confirm({
                            title: '删除这条问答？',
                            description: q.question,
                            confirmLabel: '删除问答',
                            danger: true,
                            onConfirm: async () => {
                              await change(() => codelabApi.deleteQA(q.id), '删除失败')
                            },
                          })
                        }
                        className="ui-icon-btn h-6 w-6 shrink-0 hover:text-tone-error"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                    <Tag mono>
                      {q.file}
                      {q.start_line > 0 ? `:${q.start_line}${q.end_line > q.start_line ? `-${q.end_line}` : ''}` : ''}
                    </Tag>
                    <Markdown text={q.answer} />
                  </div>
                ))}
              </div>
            )}

            {rightTab === 'quiz' && (
              <QuizPanel
                repoId={repoId}
                file={curFile}
                quizzes={quizzes}
                onOpenFile={openFile}
                onSaved={(q) => setQuizzes((prev) => [q, ...prev.filter((x) => x.id !== q.id)])}
                onMakeCard={enabled('practice') ? (text) => setCardModal({ title: `${repo?.display_name} 检验`, text }) : undefined}
              />
            )}
          </div>
        </div>
      </div>

      {versionOpen && repo && <VersionDialog repo={repo} switchable={switchable} onClose={() => setVersionOpen(false)} onDone={loadRepo} />}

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
