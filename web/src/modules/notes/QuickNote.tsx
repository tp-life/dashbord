import { useEffect, useRef, useState } from 'react'
import { CornerDownLeft, Loader2, PenLine } from 'lucide-react'
import { useShell } from '../../shell/context'
import { notesApi } from './api'

/** Splits captured text into a title (first line) and Markdown body (the rest). */
export function splitCapture(text: string): { title: string; content: string } {
  const t = text.trim()
  const nl = t.indexOf('\n')
  const first = (nl < 0 ? t : t.slice(0, nl)).replace(/^#+\s*/, '').trim()
  const rest = nl < 0 ? '' : t.slice(nl + 1).trim()
  if ([...first].length <= 60) return { title: first, content: rest }
  return { title: [...first].slice(0, 30).join('') + '…', content: t }
}

/** "随手记一笔": Enter saves a new note (first line = title), Shift+Enter adds a line. */
export function QuickNote({ onCreated, compact }: { onCreated?: () => void; compact?: boolean }) {
  const { notify } = useShell()
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const ref = useRef<HTMLTextAreaElement | null>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    el.style.height = '0px'
    el.style.height = Math.min(el.scrollHeight, 180) + 'px'
  }, [text])

  const submit = async () => {
    if (!text.trim() || busy) return
    setBusy(true)
    try {
      const { title, content } = splitCapture(text)
      await notesApi.create({ title, content, icon: '📝' })
      notify(`已记下：${title}`)
      setText('')
      onCreated?.()
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div>
      <div className="relative">
        <PenLine className="pointer-events-none absolute left-2.5 top-[11px] h-4 w-4 text-muted-soft" />
        <textarea
          ref={ref}
          rows={1}
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault()
              void submit()
            }
          }}
          placeholder="随手记一笔…（第一行作为标题，Shift+Enter 换行）"
          aria-label="快速记一笔"
          className="ui-textarea block min-h-9 resize-none py-[7px] pl-8 pr-9 text-sm leading-5"
        />
        <span className="pointer-events-none absolute right-2.5 top-[11px] text-muted-soft">
          {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <CornerDownLeft className="h-3.5 w-3.5" />}
        </span>
      </div>
      {!compact && <div className="mt-1.5 text-[12px] text-muted-soft">回车保存为新笔记，之后可在笔记里继续编辑、发布到远程机器。</div>}
    </div>
  )
}
