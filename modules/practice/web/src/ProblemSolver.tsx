// 单题训练页。编辑器快捷键仅触发当前题的运行或自评预览，最终评分须由用户确认。
import { verification } from './MistakesView'
import { useSolutionDraft } from './solutionDraft'
import { useEffect, useRef, useState, type KeyboardEvent } from 'react'
import {
  AlertTriangle,
  ArrowLeft,
  CheckCircle2,
  Clock,
  ExternalLink,
  Eye,
  FileText,
  Loader2,
  Play,
  Plus,
  RotateCcw,
  Send,
  SlidersHorizontal,
  Sparkles,
  Trash2,
  Wand2,
} from 'lucide-react'
import DOMPurify from 'dompurify'
import { DIFF_META, GRADE_LABEL, errText, formatDuration, newID } from './shared'
import { CodeEditor } from './runtime'
import { Markdown } from './runtime'
import { useShell } from './runtime'
import { CAP, useCapability, useFeatures } from './runtime'
import { Dialog, Field } from './runtime'
import { Card, Notice, Pill, RowMenu, Tag } from './runtime'
import {
  practiceApi,
  type PracticeAnswer,
  type PracticeAttempt,
  type PracticeProblem,
  type PracticeProblemFlags,
  type RunResult,
  type TestCase,
} from './api'

interface Props {
  slug: string
  mode?: 'retest' | 'daily' | 'list' | 'review' | 'free'
  onBack: () => void
  onSolved?: () => void
}

/** ProblemSolver 接收题目标识、练习模式和导航回调，返回解题工作区。加载、保存与运行错误在当前页面提示。 */
export function ProblemSolver({ slug, mode = 'free', onBack, onSolved }: Props) {
  const { notify, confirm } = useShell()
  const { enabled } = useFeatures()
  const [loading, setLoading] = useState(true)
  // 代码展示与题面阅读独立。本页调整不修改解题草稿、运行依据和账号偏好。
  const [editorSize, setEditorSize] = useState(13)
  const [editorFace, setEditorFace] = useState('inherit')
  const [editorTone, setEditorTone] = useState('auto')
  const [mobilePane, setMobilePane] = useState<'statement' | 'code'>('statement')
  const [problem, setProblem] = useState<PracticeProblem | null>(null)
  const [html, setHtml] = useState('')
  const [code, setCode] = useState('')
  const [template, setTemplate] = useState('')
  const [samples, setSamples] = useState<TestCase[]>([])
  const [customCases, setCustomCases] = useState<TestCase[]>([])
  const [attempts, setAttempts] = useState<PracticeAttempt[]>([])
  const [flags, setFlags] = useState<PracticeProblemFlags>({ slug, suspended: false, mastered: false, unordered_cmp: false })
  const [problemRunnable, setRunSupported] = useState(true)
  // 代码运行需同时满足宿主能力和容器隔离要求。
  const runnerCap = useCapability(CAP.codeRunner)
  const runSupported = problemRunnable && runnerCap.available
  const [unsupportedReason, setUnsupportedReason] = useState('')

  const [running, setRunning] = useState(false)
  const [runResult, setRunResult] = useState<RunResult | null>(null)
  const [runErr, setRunErr] = useState('')

  // Hints & Answer & Free Q&A
  const [hintsUsed, setHintsUsed] = useState(0)
  const [hints, setHints] = useState<Record<number, string>>({})
  const [hintLoading, setHintLoading] = useState(0)
  const [usedAnswer, setUsedAnswer] = useState(false)
  const [showAnswer, setShowAnswer] = useState(false)
  const [answer, setAnswer] = useState<PracticeAnswer | null>(null)
  const [answerLoading, setAnswerLoading] = useState(false)
  const [community, setCommunity] = useState<{ slug: string; title: string; author: string; summary: string; upvotes: number; url: string }[]>([])
  const [askInput, setAskInput] = useState('')
  const [askLog, setAskLog] = useState<{ q: string; a: string }[]>([])
  const [asking, setAsking] = useState(false)

  // Timer & Self-eval
  const [elapsed, setElapsed] = useState(0)
  const [evalOpen, setEvalOpen] = useState(false)
  const [grade, setGrade] = useState<'again' | 'hard' | 'good' | 'easy'>('good')
  const [notes, setNotes] = useState('')
  const [wantReview, setWantReview] = useState(true)
  // 同一份表单的网络重试使用相同操作号，重新编辑内容才开启另一次提交。窗口关闭后不持久化明文。
  const pendingAttempt = useRef<{ key: string; id: string } | null>(null)
  const [submitting, setSubmitting] = useState(false)
  const [lastSavedAttempt, setLastSavedAttempt] = useState<PracticeAttempt | null>(null)
  const [reviewing, setReviewing] = useState(false)
  const [reviewErr, setReviewErr] = useState('')

  // 通知回调可能随宿主重绘而变化。仅切题重新读稿，避免后台通知使正在输入的代码回退。
  const notifyRef = useRef(notify)
  notifyRef.current = notify
  // 复测的本机副本和服务端草稿必须使用同一独立标识，不能恢复普通训练的答案。
  const retest = mode === 'retest'
  const draft = useSolutionDraft(retest ? 'retest:' + slug : slug, setCode)
  const revision = useRef(0)
  const runSequence = useRef(0)
  const execution = useRef<AbortController | null>(null)
  // 离开题目、切换题号和手动中止都必须释放本机容器，禁止只隐藏加载状态。
  useEffect(() => () => { runSequence.current++; execution.current?.abort() }, [slug])

  useEffect(() => {
    setLoading(true)
    setRunning(false)
    setRunResult(null)
    setRunErr('')
    setHints({})
    setHintsUsed(0)
    setUsedAnswer(false)
    setShowAnswer(false)
    setElapsed(0)
    setLastSavedAttempt(null)
    setReviewErr('')
    setAskLog([])
    setCommunity([])
    let stale = false
    practiceApi
      .getProblem(slug, retest)
      .then(async (res) => {
        if (stale) return
        setProblem(res.problem)
        setHtml(res.html || '')
        await draft.initialize(res.draft_code ?? res.code_template ?? '', res.draft_version, res.draft_access)
        if (stale) return
        setTemplate(res.code_template || '')
        setSamples(res.samples || [])
        setAttempts(res.attempts || [])
        if (res.flags) setFlags(res.flags)
        setAnswer(res.answer || null)
        setRunSupported(res.run_supported)
        setUnsupportedReason(res.unsupported_reason || '')
      })
      .catch((e: unknown) => {
        if (!stale) notifyRef.current(e instanceof Error ? e.message : '题目加载失败', true)
      })
      .finally(() => {
        if (!stale) setLoading(false)
      })
    return () => {
      stale = true
    }
  }, [slug, retest])

  useEffect(() => {
    // Time spent in another tab or app does not count.
    const t = window.setInterval(() => document.hidden || setElapsed((s) => s + 1), 1000)
    return () => window.clearInterval(t)
  }, [slug])

  /** invalidate 无参数，无返回值。代码、比较方式或用例变化后立即撤销页面上的通过凭据，迟到的运行响应也失效。 */
  function invalidate() {
    revision.current++
    runSequence.current++
    execution.current?.abort()
    setRunning(false)
    setRunResult(null)
    setRunErr('')
  }

  /** handleCodeChange 接收新代码字符串，撤销旧成绩并持久保护草稿，保存失败由状态栏提示。 */
  function handleCodeChange(next: string) {
    invalidate()
    draft.edit(next)
  }

  /** changeCases 接收用例数组的更新函数，无返回值。即使用户将用例改回原值也要重新运行。 */
  function changeCases(update: (prev: TestCase[]) => TestCase[]) {
    invalidate()
    setCustomCases(update)
  }

  const replaceCode = (next: string, title: string) => {
    if (!code.trim() || code === next || code === template) {
      handleCodeChange(next)
      setMobilePane('code')
      return
    }
    confirm({
      title,
      description: '编辑器里现在的代码会被替换。',
      confirmLabel: '替换',
      danger: true,
      onConfirm: () => {
        handleCodeChange(next)
        setMobilePane('code')
      },
    })
  }

  const deleteAttempt = (a: PracticeAttempt) =>
    confirm({
      title: '删除这条做题记录？',
      description: '复习时间会按剩下的记录重新计算，删除会同步到其他设备。',
      confirmLabel: '删除',
      danger: true,
      onConfirm: async () => {
        try {
          await practiceApi.deleteAttempt(a.id)
          setAttempts((prev) => prev.filter((x) => x.id !== a.id))
          setLastSavedAttempt((cur) => (cur?.id === a.id ? null : cur))
          notify('已删除做题记录')
        } catch (e: unknown) {
          notify(errText(e, '删除失败'), true)
        }
      },
    })

  /** handleRun 无参数，异步运行当前输入。仅接受最后一次请求的响应，失败不沿用先前通过的凭据。 */
  const handleRun = async () => {
    if (running || submitting || evalOpen || !runSupported) return
    const request = ++runSequence.current
    execution.current = new AbortController()
    setRunResult(null)
    setRunning(true)
    setRunErr('')
    try {
      const res = await practiceApi.runProblem(
        slug,
        code,
        customCases.filter((c) => c.input.trim()),
        execution.current.signal,
      )
      if (request === runSequence.current) setRunResult(res)
    } catch (e: unknown) {
      if (request === runSequence.current) setRunErr(e instanceof Error ? e.message : '运行失败')
    } finally {
      if (request === runSequence.current) setRunning(false)
    }
  }

  /** handleFormat 无参数，异步格式化当前代码。响应到达时已继续编辑则丢弃旧文本，失败通过通知展示。 */
  const handleFormat = async () => {
    const expected = revision.current
    try {
      const res = await practiceApi.formatGo(slug, code)
      if (expected === revision.current) handleCodeChange(res.code)
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '格式化失败', true)
    }
  }

  const requestHint = async (level: number) => {
    setHintLoading(level)
    try {
      const res = await practiceApi.hint(slug, level, code)
      setHints((prev) => ({ ...prev, [level]: res.hint }))
      setHintsUsed((h) => Math.max(h, level))
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '获取提示失败', true)
    } finally {
      setHintLoading(0)
    }
  }

  /** doRevealAnswer 接收重新生成标记，异步展示答案。每次进入解题均独立记录辅助情况，失败显示通知。 */
  const doRevealAnswer = async (regenerate: boolean) => {
    setUsedAnswer(true)
    setShowAnswer(true)
    if (!answer || regenerate) {
      setAnswerLoading(true)
      try {
        const ans = await practiceApi.answer(slug, regenerate)
        setAnswer(ans)
      } catch (e: unknown) {
        notify(e instanceof Error ? e.message : '生成参考答案失败', true)
      } finally {
        setAnswerLoading(false)
      }
    }
    if (community.length === 0) {
      practiceApi
        .communitySolutions(slug)
        .then((r) => setCommunity(r.items || []))
        .catch(() => {})
    }
  }

  const revealAnswer = (regenerate = false) => {
    if (!showAnswer && !usedAnswer) {
      confirm({
        title: '查看参考答案？',
        description: '查看后，本次有效评分为「没做出」，仍可填写原始自评。',
        confirmLabel: '查看答案',
        danger: false,
        onConfirm: () => doRevealAnswer(regenerate),
      })
      return
    }
    void doRevealAnswer(regenerate)
  }

  const handleAsk = async () => {
    if (!askInput.trim()) return
    const q = askInput.trim()
    setAskInput('')
    setAsking(true)
    try {
      const res = await practiceApi.askProblem(slug, q, code, askLog)
      // 自由问答也会泄露解题思路，收到有效答复后至少按一级提示处理。
      if (res.answer.trim()) setHintsUsed(level => Math.max(1, level))
      setAskLog((prev) => [...prev, { q, a: res.answer }])
    } catch (e: unknown) {
      setAskInput(q)
      notify(e instanceof Error ? e.message : '提问失败', true)
    } finally {
      setAsking(false)
    }
  }

  const toggleFlag = async (patch: Partial<PracticeProblemFlags>) => {
    if (patch.unordered_cmp !== undefined) invalidate()
    const before = flags
    const next = { ...flags, ...patch, slug }
    setFlags(next)
    try {
      await practiceApi.saveFlags(slug, next)
    } catch (e: unknown) {
      setFlags(before)
      notify(errText(e, '保存失败'), true)
    }
  }

  /** openEval 无参数，根据本题辅助记录准备自评选项，无返回值。运行或提交中忽略重复操作。 */
  const openEval = () => {
    if (running || submitting || evalOpen || asking || hintLoading || answerLoading) return
    if (usedAnswer) setGrade('again')
    else if (hintsUsed > 0) setGrade('hard')
    else setGrade('good')
    setEvalOpen(true)
  }

  /** editorKey 接收编辑区键盘事件，无返回值。只接管约定组合键，避免输入法选词和长按触发提交或启动多个运行器。 */
  function editorKey(e: KeyboardEvent<HTMLDivElement>) {
    if (e.defaultPrevented || e.altKey || !(e.metaKey || e.ctrlKey) || e.key !== 'Enter') return
    if (e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229 || e.repeat) return
    e.preventDefault()
    e.stopPropagation()
    if (e.shiftKey) {
      if (runSupported) void handleRun()
      else notify('本题暂时无法在本机运行', true)
    } else openEval()
  }

  /** submitAttempt 无参数，异步提交自评和当前输入对应的运行凭据。校验失败保留自评，写入失败不关闭表单。 */
  const submitAttempt = async () => {
    setSubmitting(true)
    try {
      const key = JSON.stringify([slug, mode, grade, hintsUsed, usedAnswer, runResult?.run_id, code, notes])
      if (pendingAttempt.current?.key !== key) pendingAttempt.current = { key, id: newID() }
      const saved = await practiceApi.createAttempt(slug, {
        operation: pendingAttempt.current.id,
        mode,
        grade,
        hints_used: hintsUsed,
        used_answer: usedAnswer,
        run_id: runResult?.run_id,
        custom_cases: customCases.filter(c => c.input.trim()),
        code,
        duration_s: elapsed,
        notes,
      })
      pendingAttempt.current = null
      setLastSavedAttempt(saved)
      setAttempts((prev) => [...prev, saved])
      setEvalOpen(false)
      notify(runResult?.passed_all && !saved.passed ? '已保存自评，运行凭据已失效，请重新运行验证' : '已保存本次做题记录')
      onSolved?.()
      if (wantReview && code.trim()) void requestReview(saved.id)
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '提交记录失败', true)
    } finally {
      setSubmitting(false)
    }
  }

  // Runs after the attempt is saved, so a slow or failing model never blocks the record.
  const requestReview = async (id: string) => {
    setReviewing(true)
    setReviewErr('')
    try {
      const done = await practiceApi.reviewAttempt(id)
      setLastSavedAttempt((cur) => (cur?.id === id ? done : cur))
      setAttempts((prev) => prev.map((a) => (a.id === id ? done : a)))
    } catch (e: unknown) {
      setReviewErr(e instanceof Error ? e.message : 'AI 点评失败')
    } finally {
      setReviewing(false)
    }
  }

  const saveAttemptToNote = async (attId: string) => {
    try {
      const r = await practiceApi.saveAttemptNote(attId)
      notify('已存为笔记', { link: { module: 'notes', tab: r.note_id }, actionLabel: '打开笔记' })
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '存为笔记失败', true)
    }
  }

  const fmtTime = (s: number) => `${String(Math.floor(s / 60)).padStart(2, '0')}:${String(s % 60).padStart(2, '0')}`
  const errLines = (runResult?.compile_errors || []).map((e) => e.line)
  const diffMeta = problem?.difficulty ? DIFF_META[problem.difficulty] : undefined

  if (loading) {
    return (
      <div className="flex h-full flex-col bg-page">
        <div className="flex h-12 shrink-0 items-center gap-3 border-b border-hairline bg-canvas px-4">
          <div className="ui-skeleton h-6 w-56" />
        </div>
        <div className="grid min-h-0 flex-1 grid-cols-1 gap-4 p-5 lg:grid-cols-12">
          <div className="ui-skeleton lg:col-span-5" />
          <div className="ui-skeleton lg:col-span-7" />
        </div>
      </div>
    )
  }

  if (!problem) return <Notice tone="error">题目或草稿未能加载，已暂停编辑。<button className="underline" onClick={onBack}>返回</button></Notice>

  return (
    <div className="flex h-full min-h-0 flex-col bg-page">
      {/* Top Bar */}
      <div className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-hairline bg-canvas px-2.5 sm:gap-3 sm:px-4">
        <div className="flex min-w-0 items-center gap-2 sm:gap-2.5">
          <button type="button" onClick={onBack} aria-label="返回题目列表" title="返回" className="ui-icon-btn h-8 w-8 shrink-0">
            <ArrowLeft className="h-4 w-4" />
          </button>
          <h2 className="truncate text-[13.5px] font-semibold text-ink sm:text-[14px]">
            {problem?.frontend_id ? `${problem.frontend_id}. ` : ''}
            {problem?.title_cn || problem?.title || slug}
          </h2>
          {retest && <Tag>独立复测</Tag>}
          {diffMeta && <Pill tone={diffMeta.tone}>{diffMeta.label}</Pill>}
          <div className="hidden items-center gap-1 md:flex">
            {(problem?.tags || []).slice(0, 3).map((t) => (
              <Tag key={t}>{t}</Tag>
            ))}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-1.5 sm:gap-2">
          <span className="inline-flex h-7 items-center gap-1 rounded-md border border-hairline bg-surface px-2 font-mono text-[11.5px] tabular-nums text-muted sm:gap-1.5 sm:px-2.5 sm:text-[12px]">
            <Clock className="h-3.5 w-3.5" />
            {fmtTime(elapsed)}
          </span>
          <RowMenu
            label="题目选项"
            icon={SlidersHorizontal}
            items={[
              {
                label: '无序比较（忽略返回顺序）',
                checked: flags.unordered_cmp,
                onClick: () => void toggleFlag({ unordered_cmp: !flags.unordered_cmp }),
              },
              {
                label: '标记为已掌握',
                checked: flags.mastered,
                onClick: () => void toggleFlag({ mastered: !flags.mastered }),
              },
              {
                label: '暂停复习排期',
                checked: flags.suspended,
                onClick: () => void toggleFlag({ suspended: !flags.suspended }),
              },
            ]}
          />
        </div>
      </div>

      {/* Mobile pane toggle (< lg) */}
      <div className="ui-tab-bar shrink-0 lg:hidden">
        <button type="button" data-active={mobilePane === 'statement'} onClick={() => setMobilePane('statement')} className="ui-tab flex-1">
          题面与提示
        </button>
        <button type="button" data-active={mobilePane === 'code'} onClick={() => setMobilePane('code')} className="ui-tab flex-1">
          代码与运行
        </button>
      </div>

      {/* Main Split Pane */}
      <div className="grid min-h-0 flex-1 grid-cols-1 lg:grid-cols-12">
        {/* Left: Statement, Samples, Hints, Answer, Q&A */}
        <div className={`${mobilePane === 'statement' ? 'flex' : 'hidden'} min-h-0 flex-col gap-4 overflow-y-auto [&>*]:shrink-0 bg-canvas p-4 sm:p-5 lg:col-span-5 lg:flex lg:border-r lg:border-hairline`}>
          <div
            className="note-prose overflow-x-auto text-[13px] leading-relaxed"
            dangerouslySetInnerHTML={{ __html: DOMPurify.sanitize(html || '<p>暂无缓存题面，请检查网络后重试。</p>') }}
          />

          {/* Samples */}
          {samples.length > 0 && (
            <div className="space-y-2 border-t border-hairline-soft pt-4">
              <div className="text-[13px] font-semibold text-ink">示例用例</div>
              <div className="space-y-2">
                {samples.map((s, i) => (
                  <div key={i} className="space-y-1 rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[12px]">
                    <div className="text-[11px] text-muted">{s.name}</div>
                    <div className="text-body">
                      <span className="text-muted">输入：</span>
                      <span className="text-ink">{s.input.replace(/\n/g, ' | ')}</span>
                    </div>
                    {s.expected && (
                      <div className="text-body">
                        <span className="text-muted">输出：</span>
                        <span className="text-tone-ok">{s.expected}</span>
                      </div>
                    )}
                  </div>
                ))}
              </div>
            </div>
          )}

          {/* Tiered AI Hints + Answer */}
          <div className="space-y-2.5 border-t border-hairline-soft pt-4">
            <div className="flex flex-wrap items-center gap-1.5">
              {[1, 2, 3].map((lv) => (
                <button
                  key={lv}
                  type="button"
                  disabled={hintLoading !== 0}
                  onClick={() => requestHint(lv)}
                  className={`ui-btn ui-btn-sm ${hints[lv] ? 'border-primary/40 bg-primary-soft text-primary-ink' : ''}`}
                >
                  {hintLoading === lv ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
                  {hintLoading === lv ? '思考中…' : `提示 ${lv}`}
                </button>
              ))}
              <button type="button" onClick={() => revealAnswer(false)} className="ui-btn ui-btn-sm ml-auto">
                <Eye className="h-3.5 w-3.5" /> 查看答案
              </button>
            </div>
            {[1, 2, 3].map((lv) =>
              hints[lv] ? (
                <div key={lv} className="rounded-lg border border-hairline-soft bg-surface p-3">
                  <div className="mb-1 text-[12px] font-semibold text-primary-ink">提示 {lv}</div>
                  <Markdown text={hints[lv]} />
                </div>
              ) : null,
            )}
          </div>

          {/* Reference Answer */}
          {showAnswer && (
            <Card
              title="AI 参考解"
              actions={
                <div className="flex items-center gap-2">
                  {answer?.verify_note && <Pill tone={answer.verified ? 'ok' : 'warn'}>{answer.verify_note}</Pill>}
                  <button type="button" onClick={() => revealAnswer(true)} disabled={answerLoading} className="ui-btn ui-btn-sm">
                    重新生成
                  </button>
                </div>
              }
            >
              {answerLoading && (
                <div className="space-y-2">
                  <div className="text-[12px] text-muted">正在生成并本机验证参考解…</div>
                  <div className="ui-skeleton h-20" />
                </div>
              )}
              {answer && (
                <div className="max-h-[28rem] overflow-y-auto rounded-lg bg-surface p-3">
                  <Markdown text={answer.approach_md} />
                </div>
              )}
              {community.length > 0 && (
                <div className="mt-3 space-y-1.5 border-t border-hairline-soft pt-3">
                  <div className="text-[12px] font-medium text-muted">力扣社区高赞 Go 题解</div>
                  {community.map((cs) => (
                    <a
                      key={cs.slug}
                      href={cs.url}
                      target="_blank"
                      rel="noreferrer"
                      className="ui-row-hover flex items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-[12px]"
                    >
                      <span className="truncate text-ink">
                        {cs.title} · <span className="text-muted">@{cs.author}</span>
                      </span>
                      <span className="flex shrink-0 items-center gap-1 font-mono text-[11px] tabular-nums text-muted">
                        {cs.upvotes} <ExternalLink className="h-3 w-3" />
                      </span>
                    </a>
                  ))}
                </div>
              )}
            </Card>
          )}

          {/* Last Attempt AI Review */}
          {lastSavedAttempt && (
            <Card
              accent="ok"
              title={`已记录本次做题（自评：${GRADE_LABEL[lastSavedAttempt.grade] || lastSavedAttempt.grade}）`}
              actions={
                enabled('notes') ? (
                  <button type="button" onClick={() => saveAttemptToNote(lastSavedAttempt.id)} className="ui-btn ui-btn-sm">
                    <FileText className="h-3.5 w-3.5" /> 存为笔记
                  </button>
                ) : undefined
              }
            >
              {lastSavedAttempt.ai_review ? (
                <Markdown text={lastSavedAttempt.ai_review} />
              ) : reviewing ? (
                <div className="flex items-center gap-2 text-[12px] text-muted">
                  <Loader2 className="h-3.5 w-3.5 animate-spin" /> 正在点评，可以先做别的…
                </div>
              ) : (
                <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted">
                  <span>{reviewErr ? `点评失败：${reviewErr}` : '本次还没有 AI 点评。'}</span>
                  {lastSavedAttempt.code.trim() && (
                    <button type="button" onClick={() => void requestReview(lastSavedAttempt.id)} className="ui-btn ui-btn-sm">
                      <Sparkles className="h-3.5 w-3.5" /> {reviewErr ? '重试' : 'AI 点评'}
                    </button>
                  )}
                </div>
              )}
            </Card>
          )}

          {/* Earlier attempts, newest first */}
          {!retest && attempts.length > 0 && (
            <div className="space-y-2 border-t border-hairline-soft pt-4">
              <div className="text-[13px] font-semibold text-ink">做题记录（{attempts.length}）</div>
              {[...attempts]
                .sort((a, b) => Date.parse(b.finished_at) - Date.parse(a.finished_at))
                .map((a) => (
                  <details key={a.id} className="rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-[12.5px]">
                    <summary className="cursor-pointer text-body">
                      <span className="ml-1 inline-flex flex-wrap items-center gap-x-2 gap-y-1 align-middle">
                        <span className="tabular-nums text-ink">{new Date(a.finished_at).toLocaleString('zh-CN', { dateStyle: 'medium', timeStyle: 'short' })}</span>
                        <Tag>{GRADE_LABEL[a.grade] || a.grade}</Tag>
                        <Pill tone={a.assessment?.run?.result === 'passed' ? 'ok' : 'neutral'}>{verification(a.assessment)}</Pill>
                        {a.duration_s > 0 && <span className="text-muted">用时 {formatDuration(a.duration_s)}</span>}
                      </span>
                    </summary>
                    <div className="space-y-2.5 pt-2.5">
                      <p className="text-muted">{a.used_answer ? '查看过答案' : a.hints_used ? '使用过提示' : '未记录辅助'} · 原始自评 {GRADE_LABEL[a.assessment?.raw ?? ''] || '无记录'} · 有效评分 {GRADE_LABEL[a.grade]}</p>
                      {a.notes && <div className="whitespace-pre-wrap leading-relaxed text-body">{a.notes}</div>}
                      {a.code.trim() && <Markdown text={'```go\n' + a.code + '\n```'} />}
                      {a.ai_review && a.id !== lastSavedAttempt?.id && <Markdown text={a.ai_review} />}
                      <div className="flex flex-wrap gap-1.5">
                        {a.code.trim() && (
                          <button type="button" onClick={() => replaceCode(a.code, '载入这次的代码？')} className="ui-btn ui-btn-sm">
                            载入这次的代码
                          </button>
                        )}
                        <button type="button" onClick={() => deleteAttempt(a)} className="ui-btn ui-btn-sm ui-btn-ghost text-tone-error">
                          删除
                        </button>
                      </div>
                    </div>
                  </details>
                ))}
            </div>
          )}

          {/* Free Q&A */}
          <div className="space-y-2.5 border-t border-hairline-soft pt-4">
            <div className="text-[13px] font-semibold text-ink">对本题自由提问</div>
            {askLog.map((item, i) => (
              <div key={i} className="space-y-1.5 text-[13px]">
                <div className="font-medium text-primary-ink">Q：{item.q}</div>
                <div className="rounded-lg border border-hairline-soft bg-surface p-3">
                  <Markdown text={item.a} />
                </div>
              </div>
            ))}
            <div className="flex gap-2">
              <input
                value={askInput}
                onChange={(e) => setAskInput(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && handleAsk()}
                placeholder="例如：为什么这里要用单调栈？"
                className="ui-input ui-input-sm flex-1"
              />
              <button type="button" disabled={asking} onClick={handleAsk} aria-label="发送提问" className="ui-btn ui-btn-primary">
                {asking ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
              </button>
            </div>
          </div>
        </div>

        {/* 右侧编辑与运行区在手机切换题面时保持挂载，保留尚未提交的作答。 */}
        <div className={`${mobilePane === 'code' ? 'flex' : 'hidden'} min-h-0 flex-col gap-3 overflow-y-auto [&>*]:shrink-0 p-3 sm:p-4 lg:col-span-7 lg:flex`}>
          {!runSupported && (
            <Notice tone="warn" icon={AlertTriangle}>
              {!runnerCap.available
                ? `代码运行在此主机不可用：${runnerCap.reason || '当前环境不支持'}。仍可编写代码、查看答案与 AI 点评。`
                : unsupportedReason || '本题暂不支持本机运行，仍可编写代码、查看答案与 AI 点评。'}
            </Notice>
          )}

          {retest && <Notice tone="info">使用独立复测草稿，保留原解法。无辅助通过题面用例后，按实际表现自评并提交。</Notice>}
          {draft.warning && <Notice tone="warn">{draft.warning}</Notice>}
          {draft.status && <div className="flex flex-wrap items-center gap-2 text-xs text-muted" role="status">
            {draft.status}
            {!draft.remote && <button type="button" className="underline" onClick={() => void draft.flush(true)}>立即保存</button>}
          </div>}
          {draft.remote && <Card title="服务端草稿" description="编辑器中保留了本机版本。请核对后再选择。">
            <pre className="max-h-44 overflow-auto whitespace-pre-wrap text-xs">{draft.remote.code || '（空代码）'}</pre>
            <div className="mt-2 flex flex-wrap gap-2">
              <button className="ui-btn" onClick={() => { invalidate(); draft.choose(code, draft.remote!.version) }}>使用编辑器版本</button>
              <button className="ui-btn" onClick={() => { invalidate(); draft.choose(draft.remote!.code, draft.remote!.version) }}>使用服务端版本</button>
            </div>
          </Card>}
          {draft.copies.map(copy => <details key={copy.name} className="text-xs text-muted">
            <summary className="cursor-pointer">本机副本 · {new Date(copy.at).toLocaleString()}</summary>
            <pre className="max-h-36 overflow-auto whitespace-pre-wrap">{copy.code}</pre>
            <button className="ui-btn ui-btn-sm" onClick={() => replaceCode(copy.code, '载入这个本机副本？')}>载入副本</button>
            <button className="ui-btn ui-btn-sm" onClick={() => draft.remove(copy)}>移除副本</button>
          </details>)}
          <details className="text-xs text-muted">
            <summary className="cursor-pointer">代码显示 · {editorSize} px</summary>
            <div className="mt-2 flex flex-wrap items-center gap-3">
              <label>字号 <input type="range" min={12} max={22} value={editorSize} onChange={e => setEditorSize(Number(e.target.value))} /></label>
              <label>字体 <select className="ui-select" value={editorFace} onChange={e => setEditorFace(e.target.value)}>
                <option value="inherit">默认等宽</option><option value="Menlo, Consolas, monospace">Menlo / Consolas</option>
                <option value="'Courier New', monospace">Courier New</option>
              </select></label>
              <label>配色 <select className="ui-select" value={editorTone} onChange={e => setEditorTone(e.target.value)}>
                <option value="auto">跟随主题</option><option value="light">浅色高对比</option><option value="dark">深色高对比</option>
              </select></label>
            </div>
          </details>
          {/* 输入层与高亮层必须共用字号和等宽字族，否则放大后光标偏离实际代码。 */}
          <div className="flex min-h-0 flex-1 flex-col" onKeyDown={editorKey}
            style={{ fontSize: editorSize, fontFamily: editorFace === 'inherit' ? 'var(--font-mono, monospace)' : editorFace }}>
            <style>{`
              .practice-code-view, .practice-code-view pre, .practice-code-view textarea,
              .practice-code-view [aria-hidden] > div { font-size: inherit !important; font-family: inherit !important; }
              .practice-code-light { --color-canvas: #ffffff; --color-ink: #162337; }
              .practice-code-dark { --color-canvas: #121c29; --color-ink: #ecf4fb; }
              :is(.practice-code-light,.practice-code-dark) pre, :is(.practice-code-light,.practice-code-dark) pre * { color: var(--color-ink) !important; }
            `}</style>
            <CodeEditor
              value={code}
              onChange={handleCodeChange}
              errorLines={errLines}
              minHeight={360}
              className={'min-h-0 flex-1 practice-code-view practice-code-' + editorTone}
            />
          </div>

          {/* 练习工具栏 */}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              {running && <button type="button" className="ui-btn" onClick={invalidate}>停止运行</button>}
              <button type="button" disabled={!runSupported || running} onClick={handleRun} className="ui-btn ui-btn-primary">
                {running ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />}
                {running ? '运行中…' : '运行 (Ctrl/⌘ ⇧ ⏎)'}
              </button>
              <button type="button" onClick={handleFormat} className="ui-btn">
                <Wand2 className="h-3.5 w-3.5" /> 格式化
              </button>
              {template && (
                <button type="button" disabled={code === template} onClick={() => replaceCode(template, '恢复初始模板？')} className="ui-btn">
                  <RotateCcw className="h-3.5 w-3.5" /> 恢复模板
                </button>
              )}
              <button
                type="button"
                onClick={() => changeCases((prev) => [...prev, { name: `自定义 ${prev.length + 1}`, input: '', expected: '' }])}
                className="ui-btn"
              >
                <Plus className="h-3.5 w-3.5" /> 自定义用例
              </button>
            </div>
            <button type="button" disabled={running || submitting || asking || !!hintLoading || answerLoading} onClick={openEval} className="ui-btn">
              <CheckCircle2 className="h-3.5 w-3.5 text-tone-ok" /> 完成并自评 (Ctrl/⌘ ⏎)
            </button>
          </div>

          {/* Custom Cases */}
          {customCases.length > 0 && (
            <Card title="自定义用例" description="期望输出留空时将自动用已验证参考解计算">
              <div className="space-y-2">
                {customCases.map((cc, idx) => (
                  <div key={idx} className="grid grid-cols-1 items-start gap-2 sm:grid-cols-12">
                    <textarea
                      rows={2}
                      value={cc.input}
                      onChange={(e) => changeCases((prev) => prev.map((x, i) => (i === idx ? { ...x, input: e.target.value } : x)))}
                      placeholder="输入（一行一个 JSON 参数）"
                      className="ui-textarea font-mono text-[12px] sm:col-span-6"
                    />
                    <div className="flex items-center gap-2 sm:col-span-6">
                      <input
                        value={cc.expected}
                        onChange={(e) => changeCases((prev) => prev.map((x, i) => (i === idx ? { ...x, expected: e.target.value } : x)))}
                        placeholder="期望输出（可选）"
                        className="ui-input ui-input-sm min-w-0 flex-1 font-mono text-[12px]"
                      />
                      <button
                        type="button"
                        aria-label="删除用例"
                        onClick={() => changeCases((prev) => prev.filter((_, i) => i !== idx))}
                        className="ui-icon-btn shrink-0 hover:text-tone-error"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            </Card>
          )}

          {/* Run Result */}
          {runErr && (
            <Notice tone="error" icon={AlertTriangle}>
              {runErr}
            </Notice>
          )}
          {runResult && (
            <Card
              accent={!runResult.compile_ok ? 'error' : runResult.passed_all ? 'ok' : 'warn'}
              title={
                !runResult.compile_ok
                  ? '编译失败'
                  : runResult.passed_all
                    ? '所选用例通过'
                    : `通过 ${runResult.passed_count} / ${runResult.total_count} 个用例`
              }
            >
              <div className="max-h-56 space-y-2 overflow-y-auto">
                {!runResult.compile_ok ? (
                  <div className="space-y-1 font-mono text-[12px] text-tone-error">
                    {(runResult.compile_errors || []).map((ce, i) => (
                      <div key={i}>
                        第 {ce.line} 行:{ce.col} — {ce.message}
                      </div>
                    ))}
                    {(!runResult.compile_errors || runResult.compile_errors.length === 0) && (
                      <pre className="whitespace-pre-wrap">{runResult.compile_output}</pre>
                    )}
                  </div>
                ) : (
                  runResult.cases.map((c, i) => (
                    <div
                      key={i}
                      className="rounded-lg border border-hairline-soft bg-surface px-3 py-2 font-mono text-[12px]"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <Pill tone={c.observed ? 'warn' : c.passed ? 'ok' : 'error'} dot>
                          {c.name}
                        </Pill>
                        <span className="text-[11px] tabular-nums text-muted">{c.duration_ms} ms</span>
                      </div>
                      {c.error && <div className="mt-1.5 text-tone-error">{c.error}</div>}
                      {c.observed && <div className="mt-1.5 break-words text-muted">仅观察输出，未提供期望值<pre className="whitespace-pre-wrap">{c.actual}</pre></div>}
                      {!c.error && !c.passed && !c.observed && (
                        <div className="mt-1.5 space-y-0.5 text-body">
                          <div>
                            <span className="text-muted">期望：</span>
                            <span className="text-tone-ok">{c.expected}</span>
                          </div>
                          <div>
                            <span className="text-muted">实际：</span>
                            <span className="text-tone-error">{c.actual}</span>
                          </div>
                        </div>
                      )}
                      {c.stdout && (
                        <div className="mt-1.5 border-t border-hairline-soft pt-1 text-muted">stdout: {c.stdout}</div>
                      )}
                    </div>
                  ))
                )}
              </div>
            </Card>
          )}
        </div>
      </div>

      {/* Self-Evaluation Modal */}
      <Dialog
        open={evalOpen}
        title="完成并自评"
        description="根据本次解题流利度记录评分，系统会自动按当前复习策略安排下次复习时间。"
        onClose={() => setEvalOpen(false)}
        footer={
          <>
            <button type="button" onClick={() => setEvalOpen(false)} className="ui-btn">
              取消
            </button>
            <button type="button" disabled={submitting} onClick={submitAttempt} className="ui-btn ui-btn-primary">
              {submitting && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {submitting ? '提交中…' : '确认提交'}
            </button>
          </>
        }
      >
        {(usedAnswer || hintsUsed > 0) && (
          <Notice tone="warn" icon={AlertTriangle}>
            {usedAnswer ? '本次查看了参考答案，有效评分为「没做出」。可保留原始自评。' : `本次使用了 ${hintsUsed} 级提示，有效评分最高为「看了提示才做出」。可保留原始自评。`}
          </Notice>
        )}
        <div className="grid grid-cols-2 gap-2">
          {(
            [
              { id: 'easy', label: '秒杀' },
              { id: 'good', label: '有卡顿，但独立做出' },
              { id: 'hard', label: '看了提示才做出' },
              { id: 'again', label: '没做出，或看了答案' },
            ] as const
          ).map((opt) => (
            <button
              key={opt.id}
              type="button"
              onClick={() => setGrade(opt.id)}
              className={`rounded-lg border px-3 py-2 text-left text-[13px] transition-colors disabled:opacity-40 ${
                grade === opt.id
                  ? 'border-primary bg-primary-soft font-medium text-primary-ink'
                  : 'border-hairline bg-surface text-body hover:border-hairline-strong hover:text-ink'
              }`}
            >
              {opt.label}
            </button>
          ))}
        </div>
        <p className="text-xs text-muted">原始自评 {GRADE_LABEL[grade]} · 有效评分 {GRADE_LABEL[usedAnswer ? 'again' : hintsUsed && grade !== 'again' ? 'hard' : grade]} · {runResult?.run_id ? runResult.passed_all ? '用例通过，提交时复核' : '用例未通过' : '未验证'}</p>
        <Field label="解题心得与踩坑点（可选）">
          <textarea
            value={notes}
            onChange={(e) => setNotes(e.target.value)}
            rows={3}
            placeholder="记录复杂度思路、边界条件或容易写错的细节…"
            className="ui-textarea"
          />
        </Field>
        <label className="flex cursor-pointer items-center gap-2 text-[13px] text-body">
          <input type="checkbox" checked={wantReview} onChange={(e) => setWantReview(e.target.checked)} />
          提交后让 AI 点评复杂度、边界与 Go 写法
        </label>
      </Dialog>
    </div>
  )
}
