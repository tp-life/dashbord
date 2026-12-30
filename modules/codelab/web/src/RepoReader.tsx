import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowLeft,
  ChevronLeft,
  ChevronRight,
  BookOpen,
  Check,
  Code2,
  Compass,
  GitBranch,
  GraduationCap,
  FileText,
  Info,
  Loader2,
  Map as MapIcon,
  MessageSquare,
  Pencil,
  RefreshCw,
  Route,
  Square,
  StickyNote,
  Trash2,
} from 'lucide-react'
import { useCapabilityAvailable } from '@workbench/shell'
import { extractRoutes } from './httpRoutes'
import { getCodelabContext } from './setup'
import { useShell } from './runtime'
import { useFeatures } from './runtime'
import { CodeEditor } from './runtime'
import { GenerateCardsModal } from './runtime'
import { Markdown } from './runtime'
import { languageOfPath, type TokenKind, type TokenKinds } from './runtime'
import { MOD_LABEL } from './runtime'
import { Notice, Pill, Tag } from './runtime'
import { ChatGuidePanel } from './ChatGuidePanel'
import { CodeNav, type CodePos } from './CodeNav'
import { FileTree } from './FileTree'
import { PeekPanel } from './PeekPanel'
import { QuizPanel } from './QuizPanel'
import { RepoOverview } from './RepoOverview'
import { RouteStepBar } from './RouteStepBar'
import { SearchPanel } from './SearchPanel'
import { StructurePanel } from './StructurePanel'
import { SymbolPanel } from './SymbolPanel'
import { TSToolsBar, useTSTools } from './TSToolsBar'
import { VersionDialog } from './VersionDialog'
import {
  codelabApi,
  type AnalysisResult,
  type ChatScope,
  type CodelabFileRead,
  type CodelabMap,
  type CodelabMark,
  type CodelabQA,
  type CodelabQuiz,
  type CodelabRepo,
  type CodelabRoute,
  type ExploreStatus,
  type ExploreTrace,
  type RepoProfile,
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

/** RepoReader 接收仓库标识、起点、版本通知与可选的研究定位回调，返回阅读器。读取失败保留原有降级提示，不向插槽交付源码。 */
export function RepoReader({
  repoId,
  onResearch,
  start,
  rev,
  onBack,
  onReload,
}: {
  repoId: string
  onResearch?: (point: { file: string; symbol: string }) => void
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
  const [profile, setProfile] = useState<RepoProfile | null>(null)
  const [analyzing, setAnalyzing] = useState(false)

  // Top-level view mode: Overview first for fresh repos without an explicit `start` file.
  const [viewMode, setViewMode] = useState<'overview' | 'code'>(start?.file ? 'code' : 'overview')
  const [leftTab, setLeftTab] = useState<'files' | 'search' | 'struct' | 'pkgs' | 'types' | 'entry'>('files')
  const [rightTab, setRightTab] = useState<'route' | 'marks' | 'qa' | 'quiz'>('route')
  const [activeTour, setActiveTour] = useState<{ routeId: string; stepIndex: number } | null>(null)
  const [quizRouteId, setQuizRouteId] = useState<string>('')
  const [exploreStatus, setExploreStatus] = useState<ExploreStatus | null>(null)
  const [exploreTraces, setExploreTraces] = useState<ExploreTrace[]>([])
  const streamAbort = useRef<AbortController | null>(null)
  const autoMapFired = useRef(false)

  const [curFile, setCurFile] = useState('')
  const [fileContent, setFileContent] = useState('')
  const canImport = useCapabilityAvailable('devtools.import_routes.v1')
  const [importing, setImporting] = useState(false)
  const endpoints = useMemo(() => canImport && /\.(?:go|[cm]?[jt]sx?)$/i.test(curFile) ? extractRoutes(fileContent) : [], [canImport, curFile, fileContent])
  /** 确认当前文件的路由清单后创建集合。无参数和返回值，能力停用或保存失败时保留原文件。 */
  function importEndpoints() {
    const ctx = getCodelabContext()
    if (!ctx || importing) return
    const preview = endpoints.slice(0, 5).map(r => r.method + ' ' + r.path).join('\n')
    confirm({
      title: '新建调试集合',
      description: '导入当前文件的 ' + endpoints.length + ' 个静态路径，不含上层路由前缀。请在开发模块配置 base_url。\n' + preview,
      confirmLabel: '导入',
      /** 用户确认后调用开发模块。无参数，返回异步完成信号，错误通过通知展示。 */
      onConfirm: async () => {
        setImporting(true)
        try {
          const { count } = await ctx.capabilities.call<{ title: string; routes: typeof endpoints }, { count: number }>(
            'devtools.import_routes.v1',
            { title: (repo?.display_name || '源码') + ' · ' + curFile, routes: endpoints },
          )
          notify('已导入 ' + count + ' 个请求', { link: { module: 'devtools' }, actionLabel: '打开开发' })
        } catch (err) {
          notify(err instanceof Error ? err.message : '导入失败', true)
        } finally {
          setImporting(false)
        }
      },
    })
  }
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
  const [chatDraft, setChatDraft] = useState<{ prompt: string; scope: ChatScope; nonce: number } | null>(null)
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
    (path: string, line?: number, opts?: { replay?: boolean; endLine?: number; keepView?: boolean }) => {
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
      setFileContent('')
      setCurFile(path)
      setRange(line ? { from: line, to: Math.max(line, opts?.endLine || line) } : null)
      setSymbolInfo(null)
      setMarkDraft(null)
      setRendered(!line)
      setMobilePane('code')
      if (!opts?.keepView) setViewMode('code')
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

  // The analysis & universal profile are loaded once per version, not on every note or finished step.
  const version = repo ? `${repo.commit}|${repo.subdir}|${repo.cloned}` : ''
  useEffect(() => {
    if (!version) return
    let stale = false
    codelabApi
      .profile(repoId)
      .then((p) => {
        if (!stale) setProfile(p)
      })
      .catch(() => {})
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
        if (!curFileRef.current && start?.file) {
          openFile(start.file, start.line)
          return
        }
        // Preload a sensible file in the background without overriding the Overview cold-start.
        const first = curFileRef.current || lastFile(repoId) || [startFile.current].find(has) || a.files[0]?.path
        if (first) {
          openFile(first, undefined, { keepView: true })
          return
        }
        void listed.then((paths) => {
          const p = paths.find((x) => /^readme(\.\w+)?$/i.test(x)) || paths.find(isTS) || paths[0]
          if (p && !stale && !curFileRef.current) openFile(p, undefined, { keepView: true })
        })
      })
      .catch(() => {
        // Non-Go repo or analysis unavailable: still preload a file quietly for code view.
        if (!curFileRef.current && start?.file) {
          openFile(start.file, start.line)
          return
        }
        void listed.then((paths) => {
          const first = lastFile(repoId) || paths.find((x) => /^readme(\.\w+)?$/i.test(x)) || paths.find(isTS) || paths[0]
          if (first && !stale && !curFileRef.current) openFile(first, undefined, { keepView: true })
        })
      })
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
  const stopStream = useCallback(() => {
    streamAbort.current?.abort()
    streamAbort.current = null
  }, [])
  useEffect(() => () => streamAbort.current?.abort(), [])

  const generateMap = useCallback(async () => {
    streamAbort.current?.abort()
    const ac = new AbortController()
    streamAbort.current = ac
    setAiBusy('map')
    setExploreStatus({ phase: 'profiling', message: '准备生成 AI 全局导览…' })
    setExploreTraces([])
    try {
      const saved = await codelabApi.genMapStream(repoId, {
        signal: ac.signal,
        onStatus: setExploreStatus,
        onTrace: (tr) => setExploreTraces((prev) => [...prev, tr]),
      })
      setArchMap(saved)
      setViewMode('overview')
    } catch (err: unknown) {
      if ((err as { name?: string })?.name !== 'AbortError') {
        notify(err instanceof Error ? err.message : '生成全局导览失败', true)
      }
    } finally {
      if (streamAbort.current === ac) streamAbort.current = null
      setAiBusy('')
      setExploreStatus(null)
    }
  }, [repoId, notify])

  const generateRoute = useCallback(
    async (goal: string, extra?: { module_name?: string; focus_files?: string[] }) => {
      const trimmed = goal.trim()
      if (!trimmed) return
      streamAbort.current?.abort()
      const ac = new AbortController()
      streamAbort.current = ac
      setAiBusy('route')
      setExploreStatus({ phase: 'profiling', message: `正在规划「${trimmed}」导读路线…` })
      setExploreTraces([])
      try {
        const saved = await codelabApi.genRouteStream(
          repoId,
          { goal: trimmed, ...extra },
          {
            signal: ac.signal,
            onStatus: setExploreStatus,
            onTrace: (tr) => setExploreTraces((prev) => [...prev, tr]),
          },
        )
        setGoalInput('')
        loadRepo()
        onReload()
        if (saved.steps.length > 0) {
          setActiveTour({ routeId: saved.id, stepIndex: 0 })
          setRightTab('route')
          const first = saved.steps[0]
          openFile(first.file, first.line || 1, { endLine: first.end_line })
        }
      } catch (err: unknown) {
        if ((err as { name?: string })?.name !== 'AbortError') {
          notify(err instanceof Error ? err.message : '生成路线失败', true)
        }
      } finally {
        if (streamAbort.current === ac) streamAbort.current = null
        setAiBusy('')
        setExploreStatus(null)
      }
    },
    [repoId, loadRepo, onReload, openFile, notify],
  )

  // Honor user's auto_gen_map setting once per newly opened repo when no current-version map exists.
  useEffect(() => {
    if (autoMapFired.current || !offerMap || !profile || !repo || aiBusy !== '') return
    if (archMap && sameVersion(archMap.commit, commit)) return
    autoMapFired.current = true
    void generateMap()
  }, [offerMap, profile, repo, archMap, commit, aiBusy, generateMap])

  const openRouteStep = useCallback(
    (rt: CodelabRoute, idx: number) => {
      const st = rt.steps[idx]
      if (!st) return
      setActiveTour({ routeId: rt.id, stepIndex: idx })
      setRightTab('route')
      openFile(st.file, st.line || 1, { endLine: st.end_line })
    },
    [openFile],
  )

  const openRouteQuiz = useCallback((routeId: string) => {
    setQuizRouteId(routeId)
    setViewMode('code')
    setRightTab('quiz')
    setMobilePane('ai')
  }, [])

  const activeTourRoute = useMemo(
    () => (activeTour ? routes.find((r) => r.id === activeTour.routeId) || null : null),
    [activeTour, routes],
  )
  const hasGoAnalysis = Boolean((analysis && analysis.packages.length > 0) || profile?.has_go_analysis)
  useEffect(() => {
    if (!hasGoAnalysis && (leftTab === 'pkgs' || leftTab === 'types' || leftTab === 'entry')) {
      setLeftTab('struct')
    }
  }, [hasGoAnalysis, leftTab])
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
      const [a, p] = await Promise.all([
        codelabApi.analyze(repoId).catch(() => null),
        codelabApi.profile(repoId, true).catch(() => null),
      ])
      if (a) {
        setAnalysis(a)
        if (!curFileRef.current && a.files.length > 0) openFile(a.files[0].path, undefined, { keepView: true })
      }
      if (p) setProfile(p)
      notify(
        a && a.packages.length > 0
          ? `分析完成：${a.packages.length} 包 · ${a.files.length} 文件`
          : `结构扫描完成：${p?.total_files ?? tree.length} 文件`,
      )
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
          <div className="flex shrink-0 items-center rounded-lg border border-hairline-soft bg-surface p-0.5 text-[12px]">
            <button
              type="button"
              onClick={() => setViewMode('overview')}
              className={`flex items-center gap-1 rounded-md px-2 py-0.5 transition ${viewMode === 'overview' ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
            >
              <Compass className="h-3 w-3" /> 总览
            </button>
            <button
              type="button"
              onClick={() => setViewMode('code')}
              className={`flex items-center gap-1 rounded-md px-2 py-0.5 transition ${viewMode === 'code' ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
            >
              <Code2 className="h-3 w-3" /> 代码
            </button>
          </div>
          {onResearch && viewMode === 'code' && /\.(go|c|h)$/.test(curFile) &&
            <button type="button" className="ui-btn ui-btn-sm" onClick={() => onResearch({ file: curFile, symbol: scope?.name ?? '' })}>选作研究节点</button>}
          <button type="button" onClick={() => setVersionOpen(true)} title="版本与阅读范围" className="ui-btn ui-btn-sm min-w-0 font-mono">
            <GitBranch className="h-3 w-3 shrink-0" />
            <span className="max-w-[140px] truncate">
              {repo?.ref || 'HEAD'}
              {repo?.subdir ? ` · ${repo.subdir}` : ''}
            </span>
          </button>
          {(analysis || profile) && (
            <span className="hidden text-[12px] text-muted md:inline">
              {hasGoAnalysis && analysis
                ? `${analysis.packages.length} 包 · ${analysis.files.length} 文件`
                : `${profile?.total_files ?? tree.length} 文件${profile?.primary_language ? ` · ${profile.primary_language}` : ''}`}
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

      {viewMode === 'overview' && repo ? (
        <RepoOverview
          repo={repo}
          profile={profile}
          archMap={archMap}
          routes={routes}
          lastFile={curFile || lastFile(repoId)}
          mapBusy={aiBusy === 'map'}
          routeBusy={aiBusy === 'route'}
          exploreStatus={exploreStatus}
          exploreTraces={exploreTraces}
          onGenMap={() => void generateMap()}
          onStopStream={stopStream}
          onGenRoute={(goal, extra) => void generateRoute(goal, extra)}
          onOpenCode={(file, line, endLine) => openFile(file, line, { endLine })}
          onOpenRouteStep={openRouteStep}
          onQuizRoute={openRouteQuiz}
        />
      ) : (
        <>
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

          {offerMap && profile && repo && !(archMap && sameVersion(archMap.commit, commit)) && (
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
                      生成 AI 全局导览
                    </button>
                  </div>
                }
              >
                仓库已扫描完成，可以让 AI 生成全局导览与推荐阅读路线。
              </Notice>
            </div>
          )}

          {/* Full-bleed 3-Pane Layout */}
          <div className="grid min-h-0 flex-1 grid-cols-1 lg:grid-cols-12">
            {/* Left: Files / Search / Adaptive Structure */}
            <div className={`${mobilePane === 'files' ? 'flex' : 'hidden'} min-h-0 flex-col bg-surface lg:col-span-3 lg:flex lg:border-r lg:border-hairline`}>
              <div className="ui-tab-bar shrink-0">
                {(hasGoAnalysis
                  ? ([
                      { id: 'files', label: '文件' },
                      { id: 'search', label: '搜索' },
                      { id: 'pkgs', label: '包图' },
                      { id: 'types', label: '类型' },
                      { id: 'entry', label: '入口' },
                    ] as const)
                  : ([
                      { id: 'files', label: '文件' },
                      { id: 'search', label: '搜索' },
                      { id: 'struct', label: '结构' },
                    ] as const)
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
                ) : leftTab === 'struct' ? (
                  <StructurePanel profile={profile} onOpen={openFile} />
                ) : !analysis || leftTab === 'files' ? (
                  <div className="px-3 py-10 text-center text-[12px] text-muted">点击右上角「重新静态分析」解析仓库结构</div>
                ) : analysis.packages.length === 0 ? (
                  <StructurePanel profile={profile} onOpen={openFile} />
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
            {endpoints.length > 0 && <button type="button" disabled={importing} className="ui-btn ui-btn-sm h-6" onClick={importEndpoints}>导入接口 · {endpoints.length}</button>}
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

          {activeTourRoute && activeTour && (
            <RouteStepBar
              route={activeTourRoute}
              stepIndex={activeTour.stepIndex}
              done={(activeTourRoute.progress || []).some((p) => p.step_index === activeTour.stepIndex)}
              onPrev={() => openRouteStep(activeTourRoute, activeTour.stepIndex - 1)}
              onNext={() => openRouteStep(activeTourRoute, activeTour.stepIndex + 1)}
              onToggleDone={() => {
                const idx = activeTour.stepIndex
                const isDone = (activeTourRoute.progress || []).some((p) => p.step_index === idx)
                void change(() => codelabApi.toggleProgress(activeTourRoute.id, idx, !isDone), '保存进度失败').then((ok) => {
                  if (ok) onReload()
                })
              }}
              onAskAI={() => {
                const st = activeTourRoute.steps[activeTour.stepIndex]
                setRightTab('qa')
                setMobilePane('ai')
                if (st) {
                  setRange(st.line ? { from: st.line, to: Math.max(st.line, st.end_line || st.line) } : null)
                  setChatDraft({
                    nonce: Date.now(),
                    prompt: `请结合路线「${activeTourRoute.goal}」的第 ${activeTour.stepIndex + 1} 步，深入解释这段实现的设计意图与上下游协作：`,
                    scope: {
                      mode: 'route_step',
                      file: st.file,
                      start_line: st.line || 1,
                      end_line: st.end_line || st.line || 1,
                      symbol: st.symbol,
                      route_id: activeTourRoute.id,
                      route_goal: activeTourRoute.goal,
                      step_index: activeTour.stepIndex,
                      step_title: st.title,
                    },
                  })
                }
              }}
              onClose={() => setActiveTour(null)}
            />
          )}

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
                { id: 'route', label: '导读路线', icon: Route },
                { id: 'qa', label: 'AI 领读', icon: MessageSquare },
                { id: 'marks', label: '笔记', icon: StickyNote },
                { id: 'quiz', label: '检验', icon: BookOpen },
              ] as const
            ).map((t) => (
              <button key={t.id} type="button" data-active={rightTab === t.id} onClick={() => setRightTab(t.id)} className="ui-tab flex-1">
                {t.label}
              </button>
            ))}
          </div>

          <div className={`min-h-0 flex-1 p-3.5 text-[13px] ${rightTab === 'qa' ? 'flex flex-col overflow-hidden' : 'space-y-3 overflow-y-auto'}`}>
            {rightTab === 'route' && (
              <>
                <form
                  onSubmit={(e) => {
                    e.preventDefault()
                    if (!goalInput.trim() || aiBusy !== '') return
                    void generateRoute(goalInput.trim())
                  }}
                  className="flex gap-2"
                >
                  <input
                    value={goalInput}
                    onChange={(e) => setGoalInput(e.target.value)}
                    placeholder="输入目标，如：搞懂请求调度与存储主流程"
                    className="ui-input ui-input-sm flex-1"
                  />
                  {aiBusy === 'route' ? (
                    <button type="button" onClick={stopStream} className="ui-btn ui-btn-sm shrink-0 text-danger">
                      <Square className="h-3 w-3" /> 停止
                    </button>
                  ) : (
                    <button type="submit" disabled={aiBusy !== '' || !goalInput.trim()} className="ui-btn ui-btn-primary ui-btn-sm shrink-0">
                      生成路线
                    </button>
                  )}
                </form>

                {aiBusy === 'route' && (
                  <div className="space-y-1.5 rounded-lg border border-accent/25 bg-accent/5 p-2.5 text-[12px]">
                    <div className="flex items-center gap-1.5 font-medium text-accent">
                      <Loader2 className="h-3.5 w-3.5 animate-spin" />
                      <span>{exploreStatus?.message || 'AI 正在查阅源码规划路线…'}</span>
                    </div>
                    {exploreTraces.length > 0 && (
                      <div className="flex flex-wrap gap-1">
                        {exploreTraces.map((tr, i) => (
                          <span key={`${tr.target}-${i}`} className="rounded bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-muted">
                            {tr.target}
                          </span>
                        ))}
                      </div>
                    )}
                  </div>
                )}

                {routes.length === 0 ? (
                  <div className="space-y-2 py-8 text-center text-[12px] text-muted">
                    <div>输入一个具体目标，AI 会先查阅真实源码再生成讲解式精读路线。</div>
                    <button type="button" onClick={() => setViewMode('overview')} className="ui-btn ui-btn-sm">
                      回到总览挑推荐路线
                    </button>
                  </div>
                ) : (
                  routes.map((rt) => {
                    const done = new Map((rt.progress || []).map((p) => [p.step_index, p]))
                    const left = rt.steps.reduce((n, st, i) => n + (done.has(i) ? 0 : st.est_min || 0), 0)
                    return (
                      <div key={rt.id} className="ui-card space-y-2.5 p-3.5">
                        <div className="flex items-start justify-between gap-2">
                          <span className="font-semibold text-ink">
                            {rt.goal}{' '}
                            <span className="font-mono text-[12px] font-normal tabular-nums text-muted">
                              ({done.size}/{rt.steps.length}){left > 0 ? ` · 约 ${left} 分钟` : ''}
                            </span>
                          </span>
                          <div className="flex shrink-0 items-center gap-1">
                            <button
                              type="button"
                              title="按本条路线出题检验"
                              onClick={() => openRouteQuiz(rt.id)}
                              className="ui-icon-btn h-6 w-6 text-muted hover:text-accent"
                            >
                              <GraduationCap className="h-3.5 w-3.5" />
                            </button>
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
                                    if (activeTour?.routeId === rt.id) setActiveTour(null)
                                    loadRepo()
                                  },
                                })
                              }
                              className="ui-icon-btn h-6 w-6 hover:text-tone-error"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        </div>
                        <div className="space-y-2">
                          {rt.steps.map((st, idx) => {
                            const isDone = done.has(idx)
                            const notes = done.get(idx)?.notes || ''
                            const editing = stepNote?.route === rt.id && stepNote.step === idx
                            const isActiveStep = activeTour?.routeId === rt.id && activeTour.stepIndex === idx
                            return (
                              <div
                                key={idx}
                                className={`flex items-start gap-2 rounded-lg p-1.5 transition ${isActiveStep ? 'bg-accent/[0.06] ring-1 ring-accent/25' : ''}`}
                              >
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
                                    onClick={() => openRouteStep(rt, idx)}
                                    className="block w-full text-left hover:underline"
                                  >
                                    {st.title ? (
                                      <div className="text-[12.5px] font-medium text-ink">
                                        {idx + 1}. {st.title}
                                      </div>
                                    ) : null}
                                    <div className="truncate font-mono text-[11.5px] text-primary">
                                      {!st.title ? `${idx + 1}. ` : ''}
                                      {st.file}
                                      {st.line ? `:${st.line}${st.end_line && st.end_line > st.line ? `-${st.end_line}` : ''}` : ''}
                                      {st.symbol ? ` · ${st.symbol}` : ''}
                                    </div>
                                  </button>
                                  {st.guide && <div className="mt-1 text-[12px] leading-relaxed text-body">{st.guide}</div>}
                                  {st.focus_points && st.focus_points.length > 0 && (
                                    <ul className="mt-1 list-disc space-y-0.5 pl-4 text-[11.5px] text-muted">
                                      {st.focus_points.map((fp, fi) => (
                                        <li key={fi}>{fp}</li>
                                      ))}
                                    </ul>
                                  )}
                                  {st.question && (
                                    <div className="mt-1 text-[12px] leading-relaxed text-muted">
                                      思考：{st.question}
                                      {st.est_min > 0 && !isDone && <span className="text-muted-soft"> · 约 {st.est_min} 分钟</span>}
                                    </div>
                                  )}
                                  {!st.question && st.est_min > 0 && !isDone && (
                                    <div className="mt-0.5 text-[11px] text-muted-soft">约 {st.est_min} 分钟</div>
                                  )}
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
              <ChatGuidePanel
                repoId={repoId}
                repoName={repo?.display_name || ''}
                curFile={curFile}
                selectionRange={range}
                enclosingSymbol={scope?.full}
                draftRequest={chatDraft}
                onClearDraftRequest={() => setChatDraft(null)}
                legacyQAs={qas}
                onDeleteLegacyQA={async (id) => {
                  await change(() => codelabApi.deleteQA(id), '删除失败')
                }}
                onOpenCode={(file, line, endLine) => openFile(file, line, { endLine })}
                onMakeCard={enabled('practice') ? (title, text) => setCardModal({ title, text }) : undefined}
                rev={rev}
              />
            )}

            {rightTab === 'quiz' && (
              <QuizPanel
                repoId={repoId}
                file={curFile}
                quizzes={quizzes}
                routes={routes}
                activeRouteId={quizRouteId}
                onSelectRouteQuiz={setQuizRouteId}
                onOpenFile={openFile}
                onSaved={(q) => setQuizzes((prev) => [q, ...prev.filter((x) => x.id !== q.id)])}
                onMakeCard={enabled('practice') ? (text) => setCardModal({ title: `${repo?.display_name} 检验`, text }) : undefined}
              />
            )}
          </div>
        </div>
      </div>
        </>
      )}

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
