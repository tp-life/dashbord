import { useEffect, useMemo, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { CornerDownLeft, ImagePlus, Loader2, Maximize2, Mic, Paperclip, PenLine, Send, Trash2 } from 'lucide-react'
import { useShell } from './runtime'
import { Dialog } from './runtime'
import { FullscreenComposer } from './runtime'
import { uploadAttachment, uploadImage } from './api'
import { prepareCapture, sendCapture } from './captureClient'
import { audioBlockMarkdown, fileBlockMarkdown, isAudioFile, isImageFile, VoiceRecorderBox } from './attachments'
import { isLikelyNetworkError, loadQuickNoteDraft, reconcileQuickNoteAfterSubmit, saveQuickNoteDraft } from './draftStore'

/** Splits captured text into a title (first line) and Markdown body (the rest). */
export function splitCapture(text: string): { title: string; content: string } {
  const t = text.trim()
  const nl = t.indexOf('\n')
  const first = (nl < 0 ? t : t.slice(0, nl)).replace(/^#+\s*/, '').trim()
  const rest = nl < 0 ? '' : t.slice(nl + 1).trim()
  if ([...first].length <= 60) return { title: first, content: rest }
  return { title: [...first].slice(0, 30).join('') + '…', content: t }
}

/** "随手记一笔": Enter saves a new note (first line = title), Shift+Enter adds a line. On mobile, tapping opens fullscreen input. */
export function QuickNote({ onCreated, compact }: { onCreated?: () => void; compact?: boolean }) {
  const { notify, mobileLayout } = useShell()
  const [text, setTextState] = useState(() => loadQuickNoteDraft())
  const textRef = useRef(text)
  const setText = (next: string | ((prev: string) => string)) => {
    setTextState((prev) => {
      const value = typeof next === 'function' ? next(prev) : next
      textRef.current = value
      saveQuickNoteDraft(value)
      return value
    })
  }
  const [busy, setBusy] = useState(false)
  const [uploading, setUploading] = useState(false)
  const [fullscreen, setFullscreen] = useState(false)
  const [voiceOpen, setVoiceOpen] = useState(false)
  const inlineRef = useRef<HTMLTextAreaElement | null>(null)
  const fullRef = useRef<HTMLTextAreaElement | null>(null)
  const fileRef = useRef<HTMLInputElement | null>(null)
  const attachRef = useRef<HTMLInputElement | null>(null)

  const minHeight = compact ? 76 : 112
  const maxHeight = compact ? 180 : 260

  useEffect(() => {
    const el = inlineRef.current
    if (!el) return
    el.style.height = '0px'
    el.style.height = Math.min(Math.max(el.scrollHeight, minHeight), maxHeight) + 'px'
  }, [text, minHeight, maxHeight, mobileLayout])

  const openFullscreen = () => {
    flushSync(() => setFullscreen(true))
    const el = fullRef.current
    if (el) {
      el.focus()
      const end = el.value.length
      el.setSelectionRange(end, end)
    }
  }

  const preview = useMemo(() => (text.trim() ? splitCapture(text) : null), [text])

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
      fullRef.current?.focus()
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
      fullRef.current?.focus()
    }
  }

  // 没有收到服务端或本机回执时保留同一份请求，重试不会生成第二篇笔记。
  const submitting = useRef<{ text: string; input: ReturnType<typeof prepareCapture> } | null>(null)
  /** 无参数，提交当前草稿快照并返回完成信号。失败由通知显示，保留未确认输入供重试。 */
  const submit = async () => {
    const snapshot = textRef.current
    if (!snapshot.trim() || busy || uploading) return
    setBusy(true)
    try {
      const { title, content } = splitCapture(snapshot)
      if (submitting.current?.text !== snapshot) {
        submitting.current = { text: snapshot, input: prepareCapture({ mode: 'quick_note', source: compact ? 'home' : 'quick_note', title, content }) }
      }
      const item = await sendCapture(submitting.current.input)
      submitting.current = null
      notify(item ? `已记下并加入收件箱：${title}` : '已暂存本机，等待联网后加入收件箱')
      // 仅移除本次已确认提交的快照 A；若用户在请求期间继续输入了 B，完整保留 B。
      const remaining = reconcileQuickNoteAfterSubmit(textRef.current, snapshot)
      setText(remaining)
      if (!remaining.trim()) setFullscreen(false)
      if (item) onCreated?.()
    } catch (e: any) {
      if (isLikelyNetworkError(e)) {
        notify('当前离线，输入已暂存本机，联网后可重试保存', true)
      } else {
        notify('保存失败：' + e.message, true)
      }
    } finally {
      setBusy(false)
    }
  }

  return (
    <div>
      <div className="overflow-hidden rounded-lg border border-hairline bg-canvas shadow-xs transition-[border-color,box-shadow] duration-[var(--duration-fast)] focus-within:border-primary focus-within:shadow-[var(--focus-ring)] hover:border-hairline-strong">
        {mobileLayout ? (
          <div
            role="button"
            tabIndex={0}
            aria-label="快速记一笔，点击全屏输入"
            onClick={openFullscreen}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault()
                openFullscreen()
              }
            }}
            style={{ minHeight }}
            className="flex cursor-text items-start gap-2.5 px-3.5 py-3 text-left"
          >
            <PenLine className="mt-1 h-4 w-4 shrink-0 text-muted-soft" />
            <div className={`min-w-0 flex-1 whitespace-pre-wrap break-words text-[15px] leading-relaxed ${text.trim() ? 'line-clamp-5 text-ink' : 'text-muted-soft'}`}>
              {text.trim() ? text : '随手记一笔…（第一行作为标题，点击全屏输入）'}
            </div>
          </div>
        ) : (
          <div className="relative">
            <PenLine className="pointer-events-none absolute left-3 top-3 h-4 w-4 text-muted-soft" />
            <textarea
              ref={inlineRef}
              rows={compact ? 3 : 4}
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
              style={{ minHeight }}
              className="block w-full resize-none bg-transparent py-2.5 pl-9 pr-3.5 text-sm leading-relaxed text-ink outline-none placeholder:text-muted-soft"
            />
          </div>
        )}

        <div className="flex items-center justify-between gap-2 border-t border-hairline-soft bg-surface/50 px-2.5 py-1.5">
          <span className="truncate text-[11.5px] text-muted-soft">
            {mobileLayout ? '点击输入区进入全屏编辑' : compact ? 'Enter 保存 · Shift+Enter 换行' : '第一行作为标题 · Enter 保存 · Shift+Enter 换行'}
          </span>
          <div className="flex shrink-0 items-center gap-1.5">
            <button
              type="button"
              onClick={openFullscreen}
              aria-label="全屏输入笔记"
              title="全屏输入"
              className="ui-btn ui-btn-ghost ui-btn-sm px-2 text-muted hover:text-ink"
            >
              <Maximize2 className="h-3.5 w-3.5" />
              {!compact && <span className="hidden sm:inline">全屏</span>}
            </button>
            <button
              type="button"
              disabled={busy || uploading || !text.trim()}
              onClick={() => void submit()}
              aria-label="保存笔记"
              className="ui-btn ui-btn-primary ui-btn-sm"
            >
              {busy || uploading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <CornerDownLeft className="h-3.5 w-3.5" />}
              {uploading ? '上传中' : '保存'}
            </button>
          </div>
        </div>
      </div>

      {!compact && <div className="mt-1.5 text-[12px] text-muted-soft">保存为新笔记后，可在笔记里继续用块编辑器排版或发布到远程机器。</div>}

      <FullscreenComposer
        open={fullscreen}
        onClose={() => setFullscreen(false)}
        ariaLabel="快速笔记全屏输入"
        title={
          <span className="flex items-center gap-1.5 text-[15px] font-semibold text-ink">
            <PenLine className="h-4 w-4 text-primary" />
            快速笔记
          </span>
        }
        headerRight={
          <button
            type="button"
            disabled={busy || uploading || !text.trim()}
            onClick={() => void submit()}
            className="ui-btn ui-btn-primary h-9 px-3.5 text-[13px]"
          >
            {busy || uploading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
            {uploading ? '附件上传中…' : '保存笔记'}
          </button>
        }
        footer={
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-1.5">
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
              <button
                type="button"
                disabled={uploading}
                onClick={() => fileRef.current?.click()}
                className="ui-btn ui-btn-ghost h-9 px-2.5 text-[13px]"
                aria-label="添加图片"
              >
                {uploading ? <Loader2 className="h-4 w-4 animate-spin" /> : <ImagePlus className="h-4 w-4" />}
                图片
              </button>
              <button
                type="button"
                disabled={uploading}
                onClick={() => setVoiceOpen(true)}
                className="ui-btn ui-btn-ghost h-9 px-2.5 text-[13px]"
                aria-label="录制语音"
              >
                <Mic className="h-4 w-4" />
                语音
              </button>
              <button
                type="button"
                disabled={uploading}
                onClick={() => attachRef.current?.click()}
                className="ui-btn ui-btn-ghost h-9 px-2.5 text-[13px]"
                aria-label="保存文件"
              >
                <Paperclip className="h-4 w-4" />
                文件
              </button>
              {text.trim() && (
                <button
                  type="button"
                  onClick={() => {
                    setText('')
                    fullRef.current?.focus()
                  }}
                  className="ui-btn ui-btn-ghost h-9 px-2.5 text-[13px] text-muted hover:text-tone-error"
                  aria-label="清空输入"
                >
                  <Trash2 className="h-4 w-4" />
                  清空
                </button>
              )}
            </div>
            <div className="flex items-center gap-2.5">
              <span className="hidden text-[12px] text-muted-soft sm:inline">⌘/Ctrl + Enter 保存</span>
              <span className="font-mono text-[12px] tabular-nums text-muted-soft">{[...text].length} 字</span>
            </div>
          </div>
        }
      >
        {preview && (
          <div className="mb-2.5 flex flex-wrap items-center gap-2 rounded-lg border border-hairline-soft bg-surface/70 px-3 py-1.5 text-[12.5px] text-muted">
            <span className="shrink-0 text-muted-soft">标题</span>
            <span className="min-w-0 flex-1 truncate font-medium text-ink">{preview.title || '无标题'}</span>
            {preview.content && <span className="shrink-0 rounded bg-surface-strong px-1.5 py-0.5 text-[11px] text-muted">含正文</span>}
          </div>
        )}
        <textarea
          ref={fullRef}
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && (e.metaKey || e.ctrlKey) && !e.nativeEvent.isComposing) {
              e.preventDefault()
              void submit()
            }
          }}
          placeholder={'随手记一笔…\n第一行将自动作为标题，换行输入正文'}
          aria-label="快速笔记输入内容"
          className="min-h-[220px] w-full flex-1 resize-none bg-transparent text-[16px] leading-relaxed text-ink outline-none placeholder:text-muted-soft"
        />
      </FullscreenComposer>

      <Dialog open={voiceOpen} title="录制语音" onClose={() => setVoiceOpen(false)}>
        <VoiceRecorderBox
          onCancel={() => setVoiceOpen(false)}
          onUploaded={({ attachment, duration }) => {
            const snippet = audioBlockMarkdown({ src: attachment.url, name: attachment.name, size: attachment.size, duration })
            setText((t) => `${t}${t && !t.endsWith('\n') ? '\n' : ''}${snippet}\n`)
            setVoiceOpen(false)
            fullRef.current?.focus()
          }}
        />
      </Dialog>
    </div>
  )
}
