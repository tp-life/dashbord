import { useState } from 'react'
import { Loader2, Star, X } from 'lucide-react'
import { useShell } from '../../../shell/context'
import { Dialog, Field } from '../../../ui/forms'
import { booksApi, STATUS_LABEL, type Book, type BookStatus } from './api'

const splitTags = (v: string) =>
  v
    .split(/[,，、;；\n]/)
    .map((t) => t.trim())
    .filter(Boolean)

/** Tag chips with a text field; Enter or a comma adds one, existing tags are offered below. */
export function TagField({ value, onChange, known }: { value: string[]; onChange: (tags: string[]) => void; known: string[] }) {
  const [text, setText] = useState('')
  const add = (v: string) => {
    const next = [...new Set([...value, ...splitTags(v)])].slice(0, 20)
    if (next.length !== value.length) onChange(next)
    setText('')
  }
  const rest = known.filter((t) => !value.includes(t) && (!text.trim() || t.toLowerCase().includes(text.trim().toLowerCase()))).slice(0, 12)
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-1.5 rounded-md border border-hairline bg-canvas px-2 py-1.5 focus-within:border-primary">
        {value.map((t) => (
          <span key={t} className="inline-flex items-center gap-1 rounded-full bg-surface-strong py-0.5 pl-2 pr-1 text-[12px] text-body">
            {t}
            <button type="button" aria-label={`移除标签 ${t}`} className="rounded-full p-0.5 text-muted hover:text-ink" onClick={() => onChange(value.filter((x) => x !== t))}>
              <X className="h-3 w-3" />
            </button>
          </span>
        ))}
        <input
          value={text}
          onChange={(e) => (/[,，、;；]$/.test(e.target.value) ? add(e.target.value) : setText(e.target.value))}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
              e.preventDefault()
              add(text)
            } else if (e.key === 'Backspace' && !text && value.length) onChange(value.slice(0, -1))
          }}
          onBlur={() => text.trim() && add(text)}
          placeholder={value.length ? '' : '输入后按回车添加'}
          aria-label="添加标签"
          className="h-6 min-w-24 flex-1 bg-transparent text-[13px] text-ink outline-none"
        />
      </div>
      {rest.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {rest.map((t) => (
            // mousedown would blur the field first and add the half-typed text as a tag
            <button key={t} type="button" onMouseDown={(e) => e.preventDefault()} onClick={() => add(t)} className="rounded-full border border-hairline px-2 py-0.5 text-[11.5px] text-muted hover:border-hairline-strong hover:text-ink">
              {t}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

/** Title, author, tags, rating and status of one book. Synced with the books module. */
export function EditBookDialog({ book, known, onClose, onSaved }: { book: Book; known: string[]; onClose: () => void; onSaved: (b: Book) => void }) {
  const { notify } = useShell()
  const [title, setTitle] = useState(book.title)
  const [author, setAuthor] = useState(book.author)
  const [tags, setTags] = useState(book.tags)
  const [rating, setRating] = useState(book.rating)
  const [status, setStatus] = useState<BookStatus>(book.status)
  const [busy, setBusy] = useState(false)
  const save = async () => {
    if (!title.trim()) return notify('书名不能为空', true)
    setBusy(true)
    try {
      onSaved(await booksApi.update(book.id, { title, author, tags, rating, status }))
      onClose()
    } catch (e: any) {
      notify('保存失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      title="编辑书籍信息"
      onClose={onClose}
      footer={
        <>
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" onClick={save} disabled={busy}>
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存
          </button>
        </>
      }
    >
      <Field label="书名">
        <input className="ui-input" value={title} onChange={(e) => setTitle(e.target.value)} maxLength={300} />
      </Field>
      <Field label="作者">
        <input className="ui-input" value={author} onChange={(e) => setAuthor(e.target.value)} maxLength={300} />
      </Field>
      <div className="space-y-1.5">
        <div className="text-[12px] font-medium text-body">标签</div>
        <TagField value={tags} onChange={setTags} known={known} />
      </div>
      <div className="grid gap-4 sm:grid-cols-2">
        <div className="space-y-1.5">
          <div className="text-[12px] font-medium text-body">评分</div>
          <div className="flex items-center gap-0.5">
            {[1, 2, 3, 4, 5].map((n) => (
              <button key={n} type="button" aria-label={`${n} 星`} aria-pressed={rating === n} title={rating === n ? '再点一次清除评分' : `${n} 星`} onClick={() => setRating(rating === n ? 0 : n)} className="p-1">
                <Star className={`h-5 w-5 ${n <= rating ? 'fill-current text-tone-warn' : 'text-muted-soft'}`} />
              </button>
            ))}
          </div>
        </div>
        <Field label="状态">
          <select className="ui-select" value={status} onChange={(e) => setStatus(e.target.value as BookStatus)}>
            {(['want', 'reading', 'finished'] as const).map((s) => (
              <option key={s} value={s}>
                {STATUS_LABEL[s]}
              </option>
            ))}
          </select>
        </Field>
      </div>
    </Dialog>
  )
}
