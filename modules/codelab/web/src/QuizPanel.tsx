import { useEffect, useMemo, useState } from 'react'
import { Layers, Loader2 } from 'lucide-react'
import { useShell } from './runtime'
import { Markdown } from './runtime'
import { Pill } from './runtime'
import { codelabApi, type CodelabQuiz, type CodelabQuizItem, type CodelabRoute } from './api'

const VERDICT: Record<string, { label: string; tone: 'ok' | 'warn' | 'error' }> = {
  good: { label: '基本正确', tone: 'ok' },
  partial: { label: '有遗漏', tone: 'warn' },
  poor: { label: '没答对', tone: 'error' },
}

/** Questions about the open file or a reading route. */
export function QuizPanel({
  repoId,
  file,
  quizzes,
  routes = [],
  activeRouteId,
  onSelectRouteQuiz,
  onOpenFile,
  onSaved,
  onMakeCard,
}: {
  repoId: string
  file: string
  quizzes: CodelabQuiz[]
  routes?: CodelabRoute[]
  activeRouteId?: string
  onSelectRouteQuiz?: (routeId: string) => void
  onOpenFile: (path: string) => void
  onSaved: (q: CodelabQuiz) => void
  onMakeCard?: (text: string) => void
}) {
  const { notify, confirm } = useShell()
  const [busy, setBusy] = useState('')
  const [drafts, setDrafts] = useState<Record<string, string>>({})
  const [mode, setMode] = useState<'file' | 'route'>(activeRouteId ? 'route' : 'file')
  const [pickedRouteId, setPickedRouteId] = useState(activeRouteId || routes[0]?.id || '')

  useEffect(() => {
    if (activeRouteId) {
      setPickedRouteId(activeRouteId)
      setMode('route')
    }
  }, [activeRouteId])

  useEffect(() => {
    if (!pickedRouteId && routes.length > 0) setPickedRouteId(routes[0].id)
  }, [routes, pickedRouteId])

  const activeRoute = useMemo(() => routes.find((r) => r.id === pickedRouteId) || null, [routes, pickedRouteId])
  const targetKey = mode === 'route' && activeRoute ? `route:${activeRoute.id}` : file
  const targetLabel = mode === 'route' && activeRoute ? `路线「${activeRoute.goal}」` : file || '当前文件'

  const quiz = useMemo(() => quizzes.find((q) => q.file === targetKey), [quizzes, targetKey])
  useEffect(() => setDrafts({}), [quiz?.id, quiz?.created_at])
  const others = quizzes.filter((q) => q.file !== targetKey)

  const routeNameById = useMemo(() => {
    const m = new Map<string, string>()
    for (const r of routes) m.set(r.id, r.goal)
    return m
  }, [routes])

  const run = async (key: string, body: { file?: string; route_id?: string; question?: string; user_answer?: string }, fail: string) => {
    setBusy(key)
    try {
      onSaved(await codelabApi.quiz(repoId, body))
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : fail, true)
    } finally {
      setBusy('')
    }
  }
  const generate = () => {
    if (mode === 'route' && activeRoute) {
      void run('gen', { route_id: activeRoute.id }, '出题失败')
    } else {
      void run('gen', { file }, '出题失败')
    }
  }
  const answered = quiz?.items.some((it) => it.answer)
  const cardText = (it: CodelabQuizItem) => `${mode === 'route' ? '路线' : '文件'}：${targetLabel}\n问题：${it.question}\n要点：${it.key_points}${it.feedback ? `\n点评：${it.feedback}` : ''}`

  return (
    <div className="space-y-3">
      {routes.length > 0 && (
        <div className="flex items-center gap-1 rounded-lg bg-surface p-0.5 text-[12px]">
          <button
            type="button"
            onClick={() => setMode('file')}
            className={`flex-1 rounded-md px-2 py-1 transition ${mode === 'file' ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
          >
            当前文件
          </button>
          <button
            type="button"
            onClick={() => setMode('route')}
            className={`flex-1 rounded-md px-2 py-1 transition ${mode === 'route' ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
          >
            按导读路线
          </button>
        </div>
      )}

      {mode === 'route' && routes.length > 0 && (
        <select
          value={pickedRouteId}
          onChange={(e) => {
            setPickedRouteId(e.target.value)
            onSelectRouteQuiz?.(e.target.value)
          }}
          className="ui-input w-full text-[12px]"
        >
          {routes.map((r) => (
            <option key={r.id} value={r.id}>
              {r.goal}
            </option>
          ))}
        </select>
      )}

      <button
        type="button"
        disabled={busy !== '' || (mode === 'route' ? !activeRoute : !file)}
        onClick={() =>
          answered
            ? confirm({ title: '重新出题？', description: '现有的题目、回答和点评会被新题替换。', confirmLabel: '重新出题', onConfirm: async () => generate() })
            : generate()
        }
        className={`ui-btn w-full max-w-full overflow-hidden ${quiz ? '' : 'ui-btn-primary'}`}
      >
        {busy === 'gen' && <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin" />}
        <span className="truncate">{busy === 'gen' ? '出题中…' : quiz ? '重新出题' : `对 ${targetLabel} 生成读后检验`}</span>
      </button>

      {quiz?.items.map((it, idx) => {
        const draft = drafts[it.question] ?? it.answer
        const verdict = VERDICT[it.verdict]
        const weak = it.verdict === 'poor' || it.verdict === 'partial'
        return (
          <div key={it.question} className="ui-card space-y-2.5 p-3.5">
            <div className="flex items-start justify-between gap-2">
              <span className="font-medium text-ink">
                {idx + 1}. {it.question}
              </span>
              {verdict && <Pill tone={verdict.tone}>{verdict.label}</Pill>}
            </div>
            <textarea
              rows={2}
              value={draft}
              aria-label={`第 ${idx + 1} 题的回答`}
              onChange={(e) => setDrafts((d) => ({ ...d, [it.question]: e.target.value }))}
              placeholder="写下你的回答…"
              className="ui-textarea text-[13px]"
            />
            <div className="flex items-center gap-2">
              <button
                type="button"
                disabled={busy !== '' || !draft.trim()}
                onClick={() =>
                  void run(
                    it.question,
                    mode === 'route' && activeRoute
                      ? { route_id: activeRoute.id, question: it.question, user_answer: draft }
                      : { file, question: it.question, user_answer: draft },
                    '点评失败',
                  )
                }
                className="ui-btn ui-btn-sm"
              >
                {busy === it.question && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {busy === it.question ? '点评中…' : it.graded_at ? '重新提交' : '提交点评'}
              </button>
              {onMakeCard && (
                <button type="button" onClick={() => onMakeCard(cardText(it))} className={`ui-btn ui-btn-sm ${weak ? 'ui-btn-primary' : 'ui-btn-ghost'}`}>
                  <Layers className="h-3 w-3" /> {weak ? '制成卡片巩固' : '存为知识卡片'}
                </button>
              )}
            </div>
            {it.feedback && (
              <div className="rounded-lg border border-hairline-soft bg-surface p-3">
                <Markdown text={it.feedback} />
              </div>
            )}
          </div>
        )
      })}

      {others.length > 0 && (
        <div className="space-y-1 border-t border-hairline-soft pt-3">
          <div className="text-[12px] text-muted">其他检验记录</div>
          {others.map((q) => {
            const weak = q.items.filter((it) => it.verdict === 'poor' || it.verdict === 'partial').length
            const isRoute = q.file.startsWith('route:')
            const rid = isRoute ? q.file.slice(6) : ''
            const label = isRoute ? `路线 · ${routeNameById.get(rid) || rid.slice(0, 8)}` : q.file
            return (
              <button
                key={q.id}
                type="button"
                onClick={() => {
                  if (isRoute) {
                    setPickedRouteId(rid)
                    setMode('route')
                    onSelectRouteQuiz?.(rid)
                  } else {
                    setMode('file')
                    onOpenFile(q.file)
                  }
                }}
                className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left hover:bg-surface-strong/70"
              >
                <span className={`truncate text-[12px] text-ink ${isRoute ? '' : 'font-mono'}`}>{label}</span>
                <span className="shrink-0 text-[12px] text-muted">
                  {q.items.filter((it) => it.graded_at).length}/{q.items.length} 已答{weak > 0 ? ` · ${weak} 题待巩固` : ''}
                </span>
              </button>
            )
          })}
        </div>
      )}
    </div>
  )
}
