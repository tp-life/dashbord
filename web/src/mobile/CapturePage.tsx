import { useEffect, useMemo, useRef, useState } from 'react'
import { CalendarClock, Check, ImagePlus, Loader2, NotebookPen, Send } from 'lucide-react'
import { useShell } from '../shell/context'
import { Segmented } from '../ui/kit'
import { notesApi, uploadImage } from '../modules/notes/api'
import { splitCapture } from '../modules/notes/QuickNote'
import { todoApi, type TodoList } from '../modules/schedule/api'
import { parseQuickTodo } from '../modules/schedule/quickParse'
import { quickToTodoInput, todoDueLabel } from '../modules/schedule/QuickAdd'
import { goMobile } from './route'

type Mode = 'note' | 'todo'

const DRAFT_KEY = 'dashbord_mobile_draft'

interface Draft {
  mode: Mode
  text: string
}

function loadDraft(): Draft {
  try {
    const d = JSON.parse(localStorage.getItem(DRAFT_KEY) || 'null') as Draft | null
    if (d && (d.mode === 'note' || d.mode === 'todo') && typeof d.text === 'string') return d
  } catch {
    // ignore
  }
  return { mode: 'note', text: '' }
}

interface Recent {
  key: string
  kind: Mode
  title: string
  detail?: string
  noteId?: string
}

/**
 * 记录: the phone's main screen. A note (first line = title) or a todo with natural-language due
 * dates ("明天 9 点 交周报"). The unsent text is kept on this device until it is saved, so closing the
 * app or losing the connection never loses it.
 */
export function CapturePage() {
  const { notify } = useShell()
  const initial = useMemo(loadDraft, [])
  const [mode, setMode] = useState<Mode>(initial.mode)
  const [text, setText] = useState(initial.text)
  const [busy, setBusy] = useState(false)
  const [uploading, setUploading] = useState(false)
  const [lists, setLists] = useState<TodoList[]>([])
  const [recent, setRecent] = useState<Recent[]>([])
  const fileRef = useRef<HTMLInputElement | null>(null)
  const areaRef = useRef<HTMLTextAreaElement | null>(null)

  useEffect(() => {
    try {
      localStorage.setItem(DRAFT_KEY, JSON.stringify({ mode, text }))
    } catch {
      // ignore
    }
  }, [mode, text])

  useEffect(() => {
    if (mode !== 'todo' || lists.length) return
    todoApi
      .lists()
      .then((r) => setLists(r.lists || []))
      .catch(() => {})
  }, [mode, lists.length])

  const parsedTodo = useMemo(() => (mode === 'todo' && text.trim() ? parseQuickTodo(text, lists) : null), [mode, text, lists])

  const addImage = async (file: File) => {
    setUploading(true)
    try {
      const url = await uploadImage(file)
      setText((t) => `${t}${t && !t.endsWith('\n') ? '\n' : ''}![](${url})\n`)
    } catch (e: any) {
      notify('图片上传失败：' + e.message, true)
    } finally {
      setUploading(false)
      if (fileRef.current) fileRef.current.value = ''
    }
  }

  const submit = async () => {
    if (!text.trim() || busy) return
    setBusy(true)
    try {
      if (mode === 'note') {
        const { title, content } = splitCapture(text)
        const n = await notesApi.create({ title, content, icon: '📝' })
        setRecent((r) => [{ key: n.id, kind: 'note' as Mode, title: title || '无标题', noteId: n.id }, ...r].slice(0, 5))
        notify(`已记下：${title || '无标题'}`)
      } else {
        if (!parsedTodo || !parsedTodo.title) {
          notify('请写下待办内容', true)
          return
        }
        await todoApi.create(quickToTodoInput(parsedTodo))
        const detail = parsedTodo.due ? todoDueLabel(parsedTodo.due, parsedTodo.allDay) : '收集箱'
        setRecent((r) => [{ key: `${Date.now()}`, kind: 'todo' as Mode, title: parsedTodo.title, detail }, ...r].slice(0, 5))
        notify(`已添加待办：${parsedTodo.title}（${detail}）`)
      }
      setText('')
      areaRef.current?.focus()
    } catch (e: any) {
      // The draft stays in the box (and in localStorage): nothing typed is lost.
      notify((navigator.onLine ? '保存失败：' : '当前离线，内容已暂存在本机：') + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="space-y-4">
      <Segmented<Mode>
        value={mode}
        onChange={setMode}
        options={[
          { value: 'note', label: '笔记' },
          { value: 'todo', label: '待办' },
        ]}
      />

      <div className="ui-card overflow-hidden">
        <textarea
          ref={areaRef}
          value={text}
          onChange={(e) => setText(e.target.value)}
          rows={mode === 'note' ? 9 : 3}
          placeholder={mode === 'note' ? '写点什么…\n第一行作为标题' : '例如：明天 9 点 交周报 !高 #工作'}
          className="block w-full resize-none bg-transparent px-4 py-3.5 text-[16px] leading-relaxed text-ink outline-none placeholder:text-muted-soft"
          enterKeyHint={mode === 'todo' ? 'done' : 'enter'}
          onKeyDown={(e) => {
            if (mode === 'todo' && e.key === 'Enter' && !e.nativeEvent.isComposing) {
              e.preventDefault()
              void submit()
            }
          }}
        />
        {mode === 'todo' && parsedTodo && (
          <div className="flex items-center gap-1.5 border-t border-hairline-soft px-4 py-2 text-[13px] text-muted">
            <CalendarClock className="h-3.5 w-3.5" />
            {parsedTodo.due ? todoDueLabel(parsedTodo.due, parsedTodo.allDay) : '无截止时间 · 放入收集箱'}
            {parsedTodo.listName && <span>· {parsedTodo.listName}</span>}
            {parsedTodo.tags.length > 0 && <span>· {parsedTodo.tags.map((t) => '#' + t).join(' ')}</span>}
          </div>
        )}
        <div className="flex items-center justify-between gap-2 border-t border-hairline-soft px-2.5 py-2">
          <div className="flex items-center gap-1">
            {mode === 'note' && (
              <>
                <input
                  ref={fileRef}
                  type="file"
                  accept="image/*"
                  className="hidden"
                  onChange={(e) => {
                    const f = e.target.files?.[0]
                    if (f) void addImage(f)
                  }}
                />
                <button type="button" className="ui-btn ui-btn-ghost h-10 px-3" disabled={uploading} onClick={() => fileRef.current?.click()} aria-label="添加图片">
                  {uploading ? <Loader2 className="h-4 w-4 animate-spin" /> : <ImagePlus className="h-4 w-4" />}
                  图片
                </button>
              </>
            )}
          </div>
          <button type="button" className="ui-btn ui-btn-primary h-10 px-4" disabled={busy || !text.trim()} onClick={() => void submit()}>
            {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : <Send className="h-4 w-4" />}
            {mode === 'note' ? '保存笔记' : '添加待办'}
          </button>
        </div>
      </div>

      {recent.length > 0 && (
        <div className="space-y-1.5">
          <div className="px-1 text-[12px] text-muted">刚刚记录</div>
          {recent.map((r) => (
            <button
              key={r.key}
              type="button"
              disabled={!r.noteId}
              onClick={() => r.noteId && goMobile({ page: 'note', id: r.noteId })}
              className="ui-card flex w-full items-center gap-2.5 px-3.5 py-3 text-left"
            >
              {r.kind === 'note' ? <NotebookPen className="h-4 w-4 shrink-0 text-muted" /> : <Check className="h-4 w-4 shrink-0 text-tone-ok" />}
              <span className="min-w-0 flex-1 truncate text-[14px] text-ink">{r.title}</span>
              {r.detail && <span className="shrink-0 text-[12px] text-muted">{r.detail}</span>}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
