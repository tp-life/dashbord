import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { ArrowUp, Copy, Loader2, MessageSquareQuote, NotebookPen, Sparkles, Square, Trash2, X } from 'lucide-react'
import { api } from '../../api'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { renderMarkdown } from '@workbench-modules/notes/markdown'
import { streamSSE, type AIMessage } from '../ai/api'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import { QuoteToNoteDialog } from './NoteTarget'

interface Turn extends AIMessage {
  /** The passage the question was about (shown above the question). */
  quote?: string
  error?: string
  pending?: boolean
}

const QUICK = [
  { label: '概括要点', prompt: '用几条要点概括这篇文章。' },
  { label: '核心观点', prompt: '这篇文章的核心观点和主要论据是什么？' },
  { label: '解释难点', prompt: '文章里有哪些概念或背景知识普通读者可能不懂？逐个简要解释。' },
  { label: '有何争议', prompt: '这篇文章有哪些值得商榷或有争议的地方？' },
  { label: '对我有什么用', prompt: '读完这篇文章，有哪些可以实际行动或借鉴的地方？' },
]

const SELECTION_TASKS = {
  translate: '把选中的这段话翻译成简体中文（已经是中文就翻译成英文），只输出译文。',
  explain: '解释选中的这段话：它在说什么、为什么这么说，结合文章上下文。',
} as const

const quoted = (s: string) => '> ' + s.trim().replace(/\n+/g, '\n> ')

/** A question and its answer (or the whole conversation) as Markdown. */
const turnsMarkdown = (turns: Turn[]) =>
  turns
    .filter((t) => t.content)
    .map((t) => (t.role === 'user' ? `${t.quote ? quoted(t.quote) + '\n\n' : ''}**问：${t.content.trim()}**` : t.content.trim()))
    .join('\n\n')

function Bubble({ t, onNote }: { t: Turn; onNote?: () => void }) {
  const { notify } = useShell()
  if (t.role === 'user')
    return (
      <div className="ml-6 space-y-1.5">
        {t.quote && <div className="line-clamp-4 border-l-2 border-hairline-strong pl-2 text-[12px] leading-relaxed text-muted">{t.quote}</div>}
        <div className="rounded-lg bg-primary-soft px-3 py-2 text-[13px] leading-relaxed text-ink">{t.content}</div>
      </div>
    )
  return (
    <div className="group space-y-1">
      {t.content ? (
        <div className="note-prose rss-ai-answer text-[13px]" dangerouslySetInnerHTML={{ __html: renderMarkdown(t.content) }} />
      ) : t.pending ? (
        <div className="flex items-center gap-2 text-[12px] text-muted">
          <Loader2 className="h-3.5 w-3.5 animate-spin" /> 思考中…
        </div>
      ) : null}
      {t.error && <div className="rounded-md bg-tone-error-soft px-2.5 py-1.5 text-[12px] text-tone-error">{t.error}</div>}
      {t.content && !t.pending && (
        <button
          type="button"
          className="visible inline-flex items-center gap-1 rounded px-1 text-[11px] text-muted-soft hover:text-ink sm:invisible sm:group-hover:visible"
          onClick={() => copyText(t.content).then((ok) => notify(ok ? '已复制' : COPY_FAILED, !ok))}
        >
          <Copy className="h-3 w-3" /> 复制
        </button>
      )}
      {t.content && !t.pending && onNote && (
        <button type="button" className="visible inline-flex items-center gap-1 rounded px-1 text-[11px] text-muted-soft hover:text-ink sm:invisible sm:group-hover:visible" onClick={onNote}>
          <NotebookPen className="h-3 w-3" /> 存为笔记
        </button>
      )}
    </div>
  )
}

/** Right-hand AI companion for the open article. */
export function CompanionPanel({
  articleId,
  chatURL,
  logURL = chatURL ? undefined : `/api/rss/articles/${articleId}/chat-log`,
  subject,
  intro,
  extraBody,
  quick = QUICK,
  pending,
  onConsumed,
  onClose,
  onOpenSettings,
}: {
  articleId: string
  /** Chat endpoint; defaults to the RSS article's. articleId still keys the conversation. */
  chatURL?: string
  /** Where the conversation is kept (this device's server only); undefined = not kept. */
  logURL?: string
  /** Title and source line (Markdown) for conversations saved to a note. */
  subject?: () => { title: string; source?: string }
  /** Text shown before the first question. */
  intro?: string
  /** Extra request fields resolved per question (e.g. the book text around the reading position). */
  extraBody?: () => Promise<Record<string, unknown>> | Record<string, unknown>
  /** Quick prompts (defaults to article ones). */
  quick?: { label: string; prompt: string }[]
  /** A request from the selection toolbar: ask about a passage. */
  pending: { quote: string; prompt?: string; seq: number } | null
  onConsumed: () => void
  onClose: () => void
  onOpenSettings: () => void
}) {
  const [turns, setTurns] = useState<Turn[]>([])
  const [input, setInput] = useState('')
  const [quote, setQuote] = useState('')
  const [busy, setBusy] = useState(false)
  const [needsSetup, setNeedsSetup] = useState(false)
  const { notify, confirm } = useShell()
  const notesOn = useFeatures().enabled('notes')
  const [note, setNote] = useState<{ markdown: string; title: string } | null>(null)
  const abort = useRef<AbortController | null>(null)
  const turnsRef = useRef(turns)
  turnsRef.current = turns
  /** The conversation on screen: changes with the article, so a late answer never lands in another one. */
  const session = useRef({})
  const ready = useRef<Promise<void>>(Promise.resolve())
  const list = useRef<HTMLDivElement | null>(null)
  const inputRef = useRef<HTMLTextAreaElement | null>(null)

  // A new article starts a new conversation.
  useEffect(() => {
    abort.current?.abort()
    setTurns([])
    setQuote('')
    setBusy(false)
    const mine = (session.current = {})
    ready.current = logURL
      ? api<{ turns: Turn[] }>(logURL).then(
          (r) => {
            if (session.current !== mine || !r.turns?.length) return
            turnsRef.current = r.turns
            setTurns(r.turns)
          },
          () => {},
        )
      : Promise.resolve()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [articleId])

  const keep = useCallback(
    (ts: Turn[]) => {
      if (!logURL) return
      const turns = ts.filter((t) => t.content && !t.error).map(({ role, content, quote }) => ({ role, content, quote }))
      api(logURL, { method: 'PUT', body: JSON.stringify({ turns }) }).catch((e) => notify('对话没有保存：' + e.message, true))
    },
    [logURL, notify],
  )
  const clear = () =>
    confirm({
      title: '清空这段对话？',
      description: '保存的问答会一起删除，无法恢复。需要留下的内容可以先存为笔记。',
      confirmLabel: '清空',
      danger: true,
      onConfirm: () => {
        abort.current?.abort()
        session.current = {}
        setTurns([])
        setBusy(false)
        keep([])
      },
    })
  const toNote = (ts: Turn[]) => {
    const s = subject?.()
    setNote({ markdown: [turnsMarkdown(ts), s?.source && `—— ${s.source}`].filter(Boolean).join('\n\n'), title: s?.title ? `${s.title} · AI 伴读` : 'AI 伴读' })
  }

  useLayoutEffect(() => {
    list.current?.scrollTo({ top: list.current.scrollHeight })
  }, [turns])

  const send = useCallback(
    async (text: string, q = quote) => {
      text = text.trim()
      if (!text || busy) return
      const mine = session.current
      setBusy(true)
      await ready.current
      if (session.current !== mine) return
      const show = (t: Turn) => session.current === mine && setTurns((ts) => [...ts.slice(0, -1), t])
      const history: Turn[] = [...turnsRef.current.filter((t) => !t.error), { role: 'user', content: text, quote: q || undefined }]
      setTurns([...history, { role: 'assistant', content: '', pending: true }])
      setInput('')
      setQuote('')
      const ctl = new AbortController()
      abort.current = ctl
      let acc = ''
      try {
        const extra = extraBody ? await extraBody() : {}
        await streamSSE(
          chatURL || `/api/rss/articles/${articleId}/chat`,
          { ...extra, messages: history.map(({ role, content }) => ({ role, content })), selection: q },
          (d) => {
            acc += d
            show({ role: 'assistant', content: acc, pending: true })
          },
          ctl.signal,
        )
        show({ role: 'assistant', content: acc })
        if (acc) keep([...history, { role: 'assistant', content: acc }])
      } catch (e: any) {
        if (e.name === 'AbortError') {
          show({ role: 'assistant', content: acc || '', error: acc ? undefined : '已停止' })
          if (acc && session.current === mine) keep([...history, { role: 'assistant', content: acc }])
        } else {
          if (e.status === 412) setNeedsSetup(true)
          show({ role: 'assistant', content: acc, error: e.message })
        }
      } finally {
        if (session.current === mine) {
          setBusy(false)
          abort.current = null
        }
      }
    },
    [articleId, chatURL, extraBody, busy, quote, keep],
  )

  // Selection toolbar requests.
  useEffect(() => {
    if (!pending) return
    onConsumed()
    if (pending.prompt) void send(pending.prompt, pending.quote)
    else {
      setQuote(pending.quote)
      requestAnimationFrame(() => inputRef.current?.focus())
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [pending?.seq])

  return (
    <aside aria-label="AI 伴读" className="flex h-full w-full max-w-[380px] shrink-0 flex-col border-l border-hairline bg-canvas pb-[env(safe-area-inset-bottom)] pt-[env(safe-area-inset-top)] sm:w-[380px] sm:pb-0 sm:pt-0">
      <div className="flex h-11 shrink-0 items-center gap-2 border-b border-hairline px-3">
        <Sparkles className="h-4 w-4 text-primary" />
        <span className="text-[13px] font-medium text-ink">AI 伴读</span>
        <div className="ml-auto flex items-center">
          {turns.length > 0 && notesOn && (
            <button type="button" className="ui-icon-btn" title="整段对话存为笔记" aria-label="整段对话存为笔记" disabled={busy} onClick={() => toNote(turns)}>
              <NotebookPen className="h-4 w-4" />
            </button>
          )}
          {turns.length > 0 && (
            <button type="button" className="ui-icon-btn" title="清空对话" aria-label="清空对话" onClick={clear}>
              <Trash2 className="h-4 w-4" />
            </button>
          )}
          <button type="button" className="ui-icon-btn" title="关闭 (a)" aria-label="关闭伴读" onClick={onClose}>
            <X className="h-4 w-4" />
          </button>
        </div>
      </div>
      <div ref={list} className="min-h-0 flex-1 space-y-4 overflow-y-auto px-4 py-4">
        {turns.length === 0 && (
          <div className="space-y-3 text-[12px] leading-relaxed text-muted">
            <p>{intro || '问问关于这篇文章的任何事。在正文里选中一段文字，可以只针对那一段翻译、解释或提问。'}</p>
            {needsSetup && (
              <p className="rounded-md bg-tone-warn-soft px-3 py-2 text-tone-warn">
                还没有配置 AI 模型。
                <button type="button" className="ml-1 underline" onClick={onOpenSettings}>
                  去设置
                </button>
              </p>
            )}
          </div>
        )}
        {turns.map((t, i) => (
          <Bubble key={i} t={t} onNote={notesOn ? () => toNote(turns[i - 1]?.role === 'user' ? [turns[i - 1], t] : [t]) : undefined} />
        ))}
      </div>
      <div className="shrink-0 border-t border-hairline p-3">
        <div className="mb-2 flex flex-wrap gap-1.5">
          {quick.map((q) => (
            <button key={q.label} type="button" disabled={busy} onClick={() => send(q.prompt)} className="shrink-0 rounded-full border border-hairline px-2.5 py-0.5 text-[12px] text-muted hover:border-hairline-strong hover:text-ink disabled:opacity-50">
              {q.label}
            </button>
          ))}
        </div>
        {quote && (
          <div className="mb-2 flex items-start gap-2 rounded-md bg-surface px-2.5 py-1.5">
            <MessageSquareQuote className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted" />
            <span className="line-clamp-3 flex-1 text-[12px] leading-relaxed text-body">{quote}</span>
            <button type="button" aria-label="移除引用" onClick={() => setQuote('')} className="text-muted-soft hover:text-ink">
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}
        <div className="relative">
          <textarea
            ref={inputRef}
            rows={2}
            value={input}
            onChange={(e) => setInput(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault()
                void send(input)
              }
            }}
            placeholder={quote ? '针对选中的段落提问…' : '提问，Enter 发送，Shift+Enter 换行'}
            className="ui-textarea min-h-[64px] resize-none pr-10 text-[13px]"
          />
          {busy ? (
            <button type="button" aria-label="停止" title="停止" onClick={() => abort.current?.abort()} className="absolute bottom-2 right-2 flex h-7 w-7 items-center justify-center rounded-md bg-ink text-canvas">
              <Square className="h-3 w-3 fill-current" />
            </button>
          ) : (
            <button type="button" aria-label="发送" disabled={!input.trim()} onClick={() => send(input)} className="absolute bottom-2 right-2 flex h-7 w-7 items-center justify-center rounded-md bg-primary text-on-primary disabled:opacity-40">
              <ArrowUp className="h-4 w-4" />
            </button>
          )}
        </div>
      </div>
      {note && <QuoteToNoteDialog markdown={note.markdown} newTitle={note.title} title="存为笔记" description="问答会加到笔记末尾，并附上出处。" onClose={() => setNote(null)} />}
    </aside>
  )
}

export interface SelectionAction {
  label: string
  icon: any
  /** range: the selection as it was when the toolbar appeared. */
  run: (text: string, range?: Range) => void
}

/** Floating toolbar above a text selection inside an article body. */
export function useSelectionToolbar(actions: (text: string) => SelectionAction[], lead?: (range: Range, done: () => void) => ReactNode) {
  const [sel, setSel] = useState<{ text: string; x: number; y: number; range: Range } | null>(null)
  const bound = useRef<{ el: HTMLElement; off: () => void } | null>(null)

  const attach = useCallback((el: HTMLElement) => {
    if (bound.current?.el === el) return
    bound.current?.off()
    let touch = false
    let timer = 0
    const show = () => {
      const s = window.getSelection()
      const text = s?.toString().trim() || ''
      if (!s || !text || s.rangeCount === 0 || !el.contains(s.anchorNode)) return setSel(null)
      const range = s.getRangeAt(0).cloneRange()
      const r = range.getBoundingClientRect()
      setSel({ text: text.slice(0, 8000), x: r.left + r.width / 2, y: r.top, range })
    }
    const later = (ms: number) => {
      window.clearTimeout(timer)
      timer = window.setTimeout(show, ms)
    }
    const onDown = (e: PointerEvent) => void (touch = e.pointerType !== 'mouse')
    const onUp = () => later(0)
    // A long press selects without a pointerup, and dragging the handles only reports the selection.
    const onSelection = () => touch && el.contains(window.getSelection()?.anchorNode ?? null) && later(300)
    el.addEventListener('pointerdown', onDown)
    el.addEventListener('pointerup', onUp)
    document.addEventListener('selectionchange', onSelection)
    bound.current = {
      el,
      off: () => {
        window.clearTimeout(timer)
        el.removeEventListener('pointerdown', onDown)
        el.removeEventListener('pointerup', onUp)
        document.removeEventListener('selectionchange', onSelection)
      },
    }
  }, [])
  useEffect(
    () => () => {
      bound.current?.off()
      bound.current = null
    },
    [],
  )

  useEffect(() => {
    if (!sel) return
    const hide = (e: Event) => {
      if ((e.target as HTMLElement)?.closest?.('[data-sel-toolbar]')) return
      setSel(null)
    }
    document.addEventListener('mousedown', hide)
    document.addEventListener('scroll', hide, true)
    window.addEventListener('keydown', hide)
    return () => {
      document.removeEventListener('mousedown', hide)
      document.removeEventListener('scroll', hide, true)
      window.removeEventListener('keydown', hide)
    }
  }, [sel])

  const pad = Math.min(200, Math.max(8, window.innerWidth / 2 - 8))
  const toolbar =
    sel &&
    createPortal(
      <div
        data-sel-toolbar
        role="toolbar"
        aria-label="选中文字操作"
        className="ui-pop fixed z-50 flex max-w-[calc(100vw-16px)] -translate-x-1/2 -translate-y-full flex-wrap items-center justify-center gap-0.5 rounded-lg border border-hairline bg-canvas p-1 shadow-lg"
        style={{ left: Math.max(pad, Math.min(window.innerWidth - pad, sel.x)), top: Math.max(48, sel.y - 8) }}
      >
        {lead?.(sel.range, () => {
          setSel(null)
          window.getSelection()?.removeAllRanges()
        })}
        {actions(sel.text).map((a) => (
          <button
            key={a.label}
            type="button"
            onClick={() => {
              a.run(sel.text, sel.range)
              setSel(null)
              window.getSelection()?.removeAllRanges()
            }}
            className="inline-flex h-7 shrink-0 items-center gap-1 whitespace-nowrap rounded-md px-2 text-[12px] text-body hover:bg-surface-strong hover:text-ink"
          >
            <a.icon className="h-3.5 w-3.5" /> {a.label}
          </button>
        ))}
      </div>,
      document.body,
    )
  return { attach, toolbar }
}

export const SELECTION_PROMPTS = SELECTION_TASKS
