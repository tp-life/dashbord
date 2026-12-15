import { useEffect, useRef, useState } from 'react'
import { BookPlus, Copy, FilePlus2, Loader2, Sparkles } from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { openLink } from '../../shell/live'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import { Dialog } from '../../ui/forms'
import { Segmented } from '../../ui/kit'
import { streamSSE } from '../ai/api'
import { notesApi } from '../notes/api'
import { projectAiApi, type HubProject } from './api'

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

  const run = async (d: '7' | '14' | '30') => {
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
        { days: Number(d) },
        (delta) => {
          acc += delta
          setText(acc)
        },
        ctrl.signal,
      )
    } catch (e: any) {
      if (e.name !== 'AbortError') setErr(e.message || '生成失败')
    } finally {
      setBusy(false)
    }
  }

  useEffect(() => {
    void run(days)
    return () => abortRef.current?.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [project.id])

  const appendToMainNote = async () => {
    if (!project.note_id || !text.trim()) return
    setSaving(true)
    try {
      await notesApi.append(project.note_id, `\n\n${text.trim()}\n`)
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
      const created = await notesApi.create({
        title: `${project.name} · 进展摘要 (${today})`,
        parent_id: project.note_id || undefined,
        content: text.trim(),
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
            onChange={(v) => {
              setDays(v)
              void run(v)
            }}
            options={[
              { value: '7', label: '近 7 天' },
              { value: '14', label: '近 14 天' },
              { value: '30', label: '近 30 天' },
            ]}
          />
          <button type="button" className="ui-btn h-8 text-[12px]" disabled={busy} onClick={() => void run(days)}>
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5 text-primary" />}
            重新生成
          </button>
        </div>

        {err ? (
          <div className="rounded-md border border-tone-error-line bg-tone-error-soft/40 p-3 text-[12.5px] text-tone-error">{err}</div>
        ) : (
          <textarea
            className="ui-textarea min-h-[320px] font-mono text-[12.5px] leading-relaxed"
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder={busy ? '正在分析提交与任务进展…' : ''}
          />
        )}
      </div>
    </Dialog>
  )
}
