import { useEffect, useMemo, useRef, useState } from 'react'
import { CalendarClock, Check, CloudOff, ImagePlus, Loader2, Mic, NotebookPen, Paperclip, Send, TriangleAlert } from 'lucide-react'
import { useShell } from '../shell/context'
import { Segmented } from '../ui/kit'
import { uploadAttachment, uploadImage } from '@workbench-modules/notes/api'
import { audioBlockMarkdown, fileBlockMarkdown, isAudioFile, isImageFile, VoiceRecorderBox } from '@workbench-modules/notes/attachments'
import { splitCapture } from '@workbench-modules/notes/QuickNote'
import { todoApi, type TodoList } from '@workbench-modules/schedule/api'
import { enqueue, onOutboxResult } from './outbox'
import { parseQuickTodo } from '@workbench-modules/schedule/quickParse'
import { quickToTodoInput, todoDueLabel } from '@workbench-modules/schedule/QuickAdd'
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

/** Opens 记录 in the given mode; an unsent draft keeps its own mode so its text is never mislabeled. */
export function startCapture(mode: Mode) {
  const d = loadDraft()
  if (!d.text.trim()) {
    try {
      localStorage.setItem(DRAFT_KEY, JSON.stringify({ mode, text: '' }))
    } catch {
      // ignore
    }
  }
  goMobile({ page: 'capture' })
}

interface Recent {
  /** The outbox entry id until the server confirmed it. */
  key: string
  kind: Mode
  title: string
  detail?: string
  noteId?: string
  status: 'queued' | 'done' | 'failed'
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
  const [voiceOpen, setVoiceOpen] = useState(false)
  const [lists, setLists] = useState<TodoList[]>([])
  const [recent, setRecent] = useState<Recent[]>([])
  const fileRef = useRef<HTMLInputElement | null>(null)
  const attachRef = useRef<HTMLInputElement | null>(null)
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

  const addFile = async (file: File) => {
    setUploading(true)
    try {
      if (isImageFile(file)) {
        const url = await uploadImage(file)
        setText((t) => `${t}${t && !t.endsWith('\n') ? '\n' : ''}![](${url})\n`)
      } else {
        const att = await uploadAttachment(file, { filename: file.name, kind: isAudioFile(file) ? 'audio' : 'file' })
        const snippet =
          att.kind === 'image'
            ? `![](${att.url})`
            : att.kind === 'audio'
              ? audioBlockMarkdown({ src: att.url, name: att.name, size: att.size })
              : fileBlockMarkdown({ src: att.url, name: att.name, size: att.size, mime: att.mime })
        setText((t) => `${t}${t && !t.endsWith('\n') ? '\n' : ''}${snippet}\n`)
      }
    } catch (e: any) {
      notify('文件上传失败：' + e.message, true)
    } finally {
      setUploading(false)
      if (attachRef.current) attachRef.current.value = ''
    }
  }

  // Track what this screen queued: confirmed notes become tappable, refused ones are flagged.
  useEffect(
    () =>
      onOutboxResult((res) => {
        setRecent((list) =>
          list.map((it) => {
            if (it.key !== res.entry.id) return it
            if (res.type === 'done') return { ...it, status: 'done', noteId: it.kind === 'note' ? res.response?.id : undefined }
            if (res.type === 'failed') {
              notify(`「${it.title}」提交失败：${res.error}`, true)
              return { ...it, status: 'failed', detail: res.error }
            }
            return it
          }),
        )
      }),
    [notify],
  )

  /**
   * The text goes into the outbox (stored on this device) and the box is cleared at once; the
   * outbox submits it now or as soon as the server is reachable again.
   */
  const submit = async () => {
    if (!text.trim() || busy) return
    setBusy(true)
    try {
      let item: Recent
      if (mode === 'note') {
        const { title, content } = splitCapture(text)
        const label = title || '无标题'
        const e = await enqueue({ kind: 'note.create', method: 'POST', path: '/api/notes', body: { title, content, icon: '📝' }, label: `笔记：${label}` })
        item = { key: e.id, kind: 'note', title: label, status: 'queued' }
      } else {
        if (!parsedTodo || !parsedTodo.title) {
          notify('请写下待办内容', true)
          return
        }
        const detail = parsedTodo.due ? todoDueLabel(parsedTodo.due, parsedTodo.allDay) : '收集箱'
        const e = await enqueue({
          kind: 'todo.create',
          method: 'POST',
          path: '/api/schedule/todos',
          body: quickToTodoInput(parsedTodo) as unknown as Record<string, unknown>,
          label: `待办：${parsedTodo.title}`,
        })
        item = { key: e.id, kind: 'todo', title: parsedTodo.title, detail, status: 'queued' }
      }
      setRecent((r) => [item, ...r].slice(0, 5))
      notify(navigator.onLine ? `已记下：${item.title}` : `当前离线，「${item.title}」已暂存在本机，联网后自动提交`)
      setText('')
      areaRef.current?.focus()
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
        {mode === 'note' && voiceOpen && (
          <div className="border-t border-hairline-soft bg-surface/60 px-3.5 py-3">
            <VoiceRecorderBox
              onCancel={() => setVoiceOpen(false)}
              onUploaded={({ attachment, duration }) => {
                const snippet = audioBlockMarkdown({ src: attachment.url, name: attachment.name, size: attachment.size, duration })
                setText((t) => {
                  const prefix = t.trim() ? `${t}${t.endsWith('\n') ? '' : '\n'}` : `${attachment.name}\n`
                  return `${prefix}${snippet}\n`
                })
                setVoiceOpen(false)
              }}
            />
          </div>
        )}
        <div className="flex items-center justify-between gap-2 border-t border-hairline-soft px-2.5 py-2">
          <div className="flex items-center gap-0.5">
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
                <input
                  ref={attachRef}
                  type="file"
                  className="hidden"
                  onChange={(e) => {
                    const f = e.target.files?.[0]
                    if (f) void addFile(f)
                  }}
                />
                <button type="button" className="ui-btn ui-btn-ghost h-10 px-2.5" disabled={uploading} onClick={() => fileRef.current?.click()} aria-label="添加图片">
                  {uploading ? <Loader2 className="h-4 w-4 animate-spin" /> : <ImagePlus className="h-4 w-4" />}
                  图片
                </button>
                <button
                  type="button"
                  className={`ui-btn ui-btn-ghost h-10 px-2.5 ${voiceOpen ? 'bg-primary-soft text-primary-ink' : ''}`}
                  disabled={uploading}
                  onClick={() => setVoiceOpen((v) => !v)}
                  aria-label="录制语音"
                >
                  <Mic className="h-4 w-4" />
                  语音
                </button>
                <button type="button" className="ui-btn ui-btn-ghost h-10 px-2.5" disabled={uploading} onClick={() => attachRef.current?.click()} aria-label="保存文件">
                  <Paperclip className="h-4 w-4" />
                  文件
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
              {r.status === 'failed' ? (
                <TriangleAlert className="h-4 w-4 shrink-0 text-tone-error" />
              ) : r.status === 'queued' ? (
                <CloudOff className="h-4 w-4 shrink-0 text-tone-warn" aria-label="待提交" />
              ) : r.kind === 'note' ? (
                <NotebookPen className="h-4 w-4 shrink-0 text-muted" />
              ) : (
                <Check className="h-4 w-4 shrink-0 text-tone-ok" />
              )}
              <span className="min-w-0 flex-1 truncate text-[14px] text-ink">{r.title}</span>
              <span className={`shrink-0 truncate text-[12px] ${r.status === 'failed' ? 'text-tone-error' : 'text-muted'}`}>
                {r.status === 'queued' ? '待提交' : r.detail}
              </span>
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
