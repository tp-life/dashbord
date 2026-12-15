import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowLeft,
  BookOpen,
  Check,
  FileText,
  Info,
  Layers,
  Loader2,
  Map as MapIcon,
  MessageSquare,
  RefreshCw,
  Route,
  Send,
  Sparkles,
  Trash2,
  X,
} from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { CodeEditor } from '../../components/CodeEditor'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { Notice, Pill, Tag } from '../../ui/kit'
import {
  codelabApi,
  type AnalysisResult,
  type CodelabFileRead,
  type CodelabMap,
  type CodelabMark,
  type CodelabQA,
  type CodelabRepo,
  type CodelabRoute,
} from './api'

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

  const [leftTab, setLeftTab] = useState<'files' | 'pkgs' | 'types' | 'entry'>('files')
  const [rightTab, setRightTab] = useState<'route' | 'map' | 'qa' | 'quiz'>('route')

  const [curFile, setCurFile] = useState('')
  const [fileContent, setFileContent] = useState('')
  const curFileRef = useRef('')
  /** Lines the next question is about; null = the whole file. */
  const [range, setRange] = useState<{ from: number; to: number } | null>(null)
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
  const [quizFile, setQuizFile] = useState('')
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
      })
      .catch(() => {})
  }, [repoId])
  useEffect(loadRepo, [loadRepo, rev])

  const fileSeq = useRef(0) // a slow response must not replace a file opened later
  const openFile = useCallback(
    (path: string, line?: number) => {
      const mine = ++fileSeq.current
      curFileRef.current = path
      saveLastFile(repoId, path)
      setCurFile(path)
      setRange(line ? { from: line, to: line } : null)
      setSymbolInfo(null)
      setMarkDraft(null)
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
        const first = [curFileRef.current, lastFile(repoId), startFile.current].find(has) || a.files[0]?.path
        if (first) openFile(first)
      })
      .catch(() => {})
    return () => {
      stale = true
    }
    // `start` only matters for the first load of this reader.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [repoId, version, openFile])

  const readSet = useMemo(() => new Set(filesRead.map((f) => f.path)), [filesRead])
  const fileMarks = useMemo(
    () => marks.filter((m) => m.file === curFile).map((m) => ({ line: m.line, kind: m.kind, note: m.content })),
    [marks, curFile],
  )

  // The innermost function or type around the selected lines, which the question will include.
  const scope = useMemo(() => {
    if (!range) return null
    const around = (analysis?.symbols || []).filter((s) => s.file === curFile && s.line <= range.from && s.end_line >= range.from)
    return around.sort((a, b) => a.end_line - a.line - (b.end_line - b.line))[0] || null
  }, [range, analysis, curFile])
  const rangeText = range ? (range.from === range.to ? `第 ${range.from} 行` : `第 ${range.from}–${range.to} 行`) : ''

  const gradeAnswer = async (idx: number) => {
    const q = quizQs[idx]
    if (!q.userAnswer?.trim()) return
    setAiBusy(`grade-${idx}`)
    try {
      const r = await codelabApi.quiz(repoId, { file: quizFile, question: q.question, user_answer: q.userAnswer })
      setQuizQs((prev) => prev.map((x, i) => (i === idx ? { ...x, feedback: r.feedback || '' } : x)))
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '点评失败', true)
    } finally {
      setAiBusy('')
    }
  }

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
          <Tag mono>{repo?.ref || 'HEAD'}</Tag>
          {analysis && (
            <span className="hidden text-[12px] text-muted md:inline">
              {analysis.packages.length} 包 · {analysis.files.length} 文件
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
              activeRange={range}
              onSelectLines={(from, to) => setRange({ from, to })}
              lineMarks={fileMarks}
              onLineClick={(ln) => {
                setRange({ from: ln, to: ln })
                setMarkDraft({ line: ln, text: '' })
              }}
              onSymbolClick={(sym) => {
                codelabApi.findSymbol(repoId, sym).then(setSymbolInfo).catch(() => {})
              }}
              className="h-full rounded-none border-0"
              minHeight={360}
            />
          </div>
          <div className="shrink-0 border-t border-hairline-soft bg-surface/60 px-3 py-1.5 text-[11px] text-muted">
            点击行号写笔记，双击标识符看定义与调用方；选中代码后提问，只针对选中的部分。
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
                      {q.file}
                      {q.start_line > 0 ? `:${q.start_line}${q.end_line > q.start_line ? `-${q.end_line}` : ''}` : ''}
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
                    const file = curFile
                    setAiBusy('quiz')
                    try {
                      const r = await codelabApi.quiz(repoId, { file })
                      setQuizFile(file)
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
                {quizQs.length > 0 && <div className="truncate font-mono text-[12px] text-muted">{quizFile}</div>}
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
                        disabled={aiBusy !== '' || !q.userAnswer?.trim()}
                        onClick={() => void gradeAnswer(idx)}
                        className="ui-btn ui-btn-sm"
                      >
                        {aiBusy === `grade-${idx}` && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                        {aiBusy === `grade-${idx}` ? '点评中…' : '提交点评'}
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
