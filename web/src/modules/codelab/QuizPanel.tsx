import { useEffect, useMemo, useState } from 'react'
import { Layers, Loader2 } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Markdown } from '../../components/Markdown'
import { Pill } from '../../ui/kit'
import { codelabApi, type CodelabQuiz, type CodelabQuizItem } from './api'

const VERDICT: Record<string, { label: string; tone: 'ok' | 'warn' | 'error' }> = {
  good: { label: '基本正确', tone: 'ok' },
  partial: { label: '有遗漏', tone: 'warn' },
  poor: { label: '没答对', tone: 'error' },
}

/** Questions about the open file. The latest quiz of every file is kept with its answers. */
export function QuizPanel({
  repoId,
  file,
  quizzes,
  onOpenFile,
  onSaved,
  onMakeCard,
}: {
  repoId: string
  file: string
  quizzes: CodelabQuiz[]
  onOpenFile: (path: string) => void
  onSaved: (q: CodelabQuiz) => void
  onMakeCard?: (text: string) => void
}) {
  const { notify, confirm } = useShell()
  const [busy, setBusy] = useState('')
  const [drafts, setDrafts] = useState<Record<string, string>>({})
  const quiz = useMemo(() => quizzes.find((q) => q.file === file), [quizzes, file])
  useEffect(() => setDrafts({}), [quiz?.id, quiz?.created_at])
  const others = quizzes.filter((q) => q.file !== file)

  const run = async (key: string, body: { file: string; question?: string; user_answer?: string }, fail: string) => {
    setBusy(key)
    try {
      onSaved(await codelabApi.quiz(repoId, body))
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : fail, true)
    } finally {
      setBusy('')
    }
  }
  const generate = () => void run('gen', { file }, '出题失败')
  const answered = quiz?.items.some((it) => it.answer)
  const cardText = (it: CodelabQuizItem) => `文件：${file}\n问题：${it.question}\n要点：${it.key_points}${it.feedback ? `\n点评：${it.feedback}` : ''}`

  return (
    <div className="space-y-3">
      <button
        type="button"
        disabled={busy !== '' || !file}
        onClick={() =>
          answered
            ? confirm({ title: '重新出题？', description: '这个文件现有的题目、回答和点评会被新题替换。', confirmLabel: '重新出题', onConfirm: async () => generate() })
            : generate()
        }
        className={`ui-btn w-full max-w-full overflow-hidden ${quiz ? '' : 'ui-btn-primary'}`}
      >
        {busy === 'gen' && <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin" />}
        <span className="truncate">{busy === 'gen' ? '出题中…' : quiz ? '重新出题' : `对 ${file || '当前文件'} 生成读后检验`}</span>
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
                onClick={() => void run(it.question, { file, question: it.question, user_answer: draft }, '点评失败')}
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
          <div className="text-[12px] text-muted">其他文件的检验</div>
          {others.map((q) => {
            const weak = q.items.filter((it) => it.verdict === 'poor' || it.verdict === 'partial').length
            return (
              <button key={q.id} type="button" onClick={() => onOpenFile(q.file)} className="flex w-full items-center justify-between gap-2 rounded-md px-2 py-1 text-left hover:bg-surface-strong/70">
                <span className="truncate font-mono text-[12px] text-ink">{q.file}</span>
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
