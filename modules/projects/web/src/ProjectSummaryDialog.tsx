import { AIReviewButton, type AIApproval } from './AIReview'
import { useEffect, useRef, useState } from 'react'
import { BookPlus, Copy, FilePlus2, Loader2, Sparkles } from 'lucide-react'
import { useShell } from './runtime'
import { useFeatures } from './runtime'
import { openLink } from './runtime'
import { copyText, COPY_FAILED } from './runtime'
import { Dialog } from './runtime'
import { Segmented } from './runtime'
import { streamSSE } from './runtime'
import { notesLink } from './notesLink'
import { projectAiApi, type HubProject } from './api'

/** 接收项目对象和关闭回调，返回摘要编辑窗。生成与笔记保存分别确认，错误留在窗口内。 */
export function ProjectSummaryDialog({
  project,
  onClose,
}: {
  project: HubProject
  onClose: () => void
}) {
  const { notify } = useShell()
  const notesEnabled = useFeatures().enabled('notes')
  const [days, setDays] = useState<'7' | '14' | '30'>('7')
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [saving, setSaving] = useState(false)
  const [err, setErr] = useState('')
  const abortRef = useRef<AbortController | null>(null)

  /** 接收已核对的授权并返回 Promise<void>，仅显示当前项目与时间区间的请求错误。 */
  const run = async (approval: AIApproval) => {
    abortRef.current?.abort()
    const ctrl = new AbortController()
    abortRef.current = ctrl
    setBusy(true)
    setErr('')
    setText('')
    let acc = ''
    try {
      await streamSSE(
        projectAiApi.summaryUrl(project.id),
        { days: Number(days), ...approval },
        (delta) => {
          if (ctrl.signal.aborted) return
          acc += delta
          setText(acc)
        },
        ctrl.signal,
      )
    } catch (e: any) {
      if (e.name !== 'AbortError') setErr(e.message || '生成失败')
    } finally {
      if (!ctrl.signal.aborted) setBusy(false)
    }
  }

  useEffect(() => {
    setBusy(false)
    setText('')
    setErr('')
    return () => abortRef.current?.abort()
  }, [project.id, days])

  const appendToMainNote = async () => {
    if (!project.note_id || !text.trim()) return
    setSaving(true)
    try {
      await notesLink.append(project.note_id, `\n\n${text.trim()}\n`)
      notify('已追加到项目主笔记', {
        actionLabel: '打开笔记',
        onClick: () => openLink({ module: 'notes', tab: project.note_id }),
      })
    } catch (e: any) {
      notify('写入笔记失败：' + (e.message || e), true)
    } finally {
      setSaving(false)
    }
  }

  const saveAsSubNote = async () => {
    if (!text.trim()) return
    setSaving(true)
    try {
      const today = new Date().toISOString().slice(0, 10)
      const created = await notesLink.create({
        title: `${project.name} · 进展摘要 (${today})`,
        parent_id: project.note_id || undefined,
        markdown: text.trim(),
      })
      notify(project.note_id ? '已保存为项目子笔记' : '已保存为新笔记', {
        actionLabel: '打开笔记',
        onClick: () => openLink({ module: 'notes', tab: created.id }),
      })
    } catch (e: any) {
      notify('创建笔记失败：' + (e.message || e), true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog
      title={`AI 进展摘要 · ${project.name}`}
      description="自动汇总区间内的 Git 提交记录、已完成/进行中任务与里程碑进展。"
      onClose={onClose}
      wide="xl"
      footer={
        <>
          <button
            type="button"
            className="ui-btn mr-auto"
            disabled={!text.trim() || busy}
            onClick={() => void copyText(text).then((ok) => notify(ok ? '已复制 Markdown' : COPY_FAILED, !ok))}
          >
            <Copy className="h-3.5 w-3.5" /> 复制
          </button>
          {notesEnabled && project.note_id && (
            <button type="button" className="ui-btn" disabled={!text.trim() || busy || saving} onClick={() => void appendToMainNote()}>
              <BookPlus className="h-3.5 w-3.5" /> 追加到项目笔记
            </button>
          )}
          {notesEnabled && (
            <button type="button" className="ui-btn ui-btn-primary" disabled={!text.trim() || busy || saving} onClick={() => void saveAsSubNote()}>
              {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <FilePlus2 className="h-3.5 w-3.5" />}
              {project.note_id ? '存为项目子笔记' : '存为笔记'}
            </button>
          )}
        </>
      }
    >
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Segmented
            value={days}
            onChange={setDays}
            options={[
              { value: '7', label: '近 7 天' },
              { value: '14', label: '近 14 天' },
              { value: '30', label: '近 30 天' },
            ]}
          />
          <AIReviewButton type="button" className="ui-btn h-8 text-[12px]" disabled={busy} url={projectAiApi.summaryUrl(project.id)}
            input={{ days: Number(days) }} onSend={run}>
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5 text-primary" />}
            {text ? '重新生成' : '预览并生成'}
          </AIReviewButton>
        </div>

        {err ? (
          <div className="rounded-md border border-tone-error-line bg-tone-error-soft/40 p-3 text-[12.5px] text-tone-error">{err}</div>
        ) : (
          <textarea
            className="ui-textarea min-h-[320px] font-mono text-[12.5px] leading-relaxed"
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder={busy ? '正在分析提交与任务进展…' : '选择日期范围，核对发送内容后生成摘要。'}
          />
        )}
      </div>
    </Dialog>
  )
}
