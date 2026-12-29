import { useCallback, useEffect, useRef, useState } from 'react'
import { BookmarkPlus, Check, CheckCircle2, Loader2, MessageSquarePlus, Send, Sparkles, Square, Trash2, X } from 'lucide-react'
import { openLink, type UiLink } from '@workbench/shell'
import { api } from '../../api'

interface CopilotSession {
  id: string
  title: string
  updated_at: string
}

interface CopilotTrace {
  tool: string
  module?: string
  summary: string
  duration_ms: number
  denied_reason?: string
}

interface CopilotCitation {
  entity: { module: string; type: string; id: string }
  label: string
  link: UiLink
}

interface ProposedAction {
  id: string
  tool: string
  title: string
  args: Record<string, any>
  status: 'pending' | 'executed' | 'failed'
  error?: string
}

interface CopilotMessage {
  id: string
  role: 'user' | 'assistant'
  content: string
  traces?: CopilotTrace[]
  citations?: CopilotCitation[]
  proposed_actions?: ProposedAction[]
}

interface PageContext {
  module: string
  type: string
  id: string
  title?: string
}

function detectPageContext(): PageContext | null {
  if (typeof window === 'undefined') return null
  const h = window.location.hash.replace(/^#/, '')
  const parts = h.split('/').filter(Boolean)
  if (parts.length < 2) return null
  const [mod, id] = parts
  if (mod === 'notes') return { module: 'notes', type: 'note', id }
  if (mod === 'projects') return { module: 'projects', type: 'project', id }
  if (mod === 'books') return { module: 'books', type: 'book', id }
  if (mod === 'codelab') return { module: 'codelab', type: 'repo', id: id.replace(/^repo:/, '') }
  if (mod === 'collect') return { module: 'collect', type: 'item', id }
  return null
}

/**
 * F5 Workbench Copilot right-side docked panel (zero-kernel-invasion via overlays + --right-dock-w).
 * Toggle with Cmd/Ctrl+J or the floating Sparkles button.
 */
export function CopilotDock() {
  const [open, setOpen] = useState(false)
  const [sessions, setSessions] = useState<CopilotSession[]>([])
  const [activeId, setActiveId] = useState('')
  const [messages, setMessages] = useState<CopilotMessage[]>([])
  const [input, setInput] = useState('')
  const [streaming, setStreaming] = useState(false)
  const [statusText, setStatusText] = useState('')
  const [streamDraft, setStreamDraft] = useState('')
  const [streamTraces, setStreamTraces] = useState<CopilotTrace[]>([])
  const [pageCtx, setPageCtx] = useState<PageContext | null>(null)
  const [selectedActionIds, setSelectedActionIds] = useState<Record<string, boolean>>({})
  const [executingMsgId, setExecutingMsgId] = useState('')
  const [savedNoteMsgId, setSavedNoteMsgId] = useState('')
  const abortRef = useRef<AbortController | null>(null)
  const endRef = useRef<HTMLDivElement | null>(null)

  // Sync --right-dock-w CSS variable so the main layout pushes cleanly beside the dock.
  useEffect(() => {
    document.documentElement.style.setProperty('--right-dock-w', open ? '380px' : '0px')
    return () => {
      document.documentElement.style.setProperty('--right-dock-w', '0px')
    }
  }, [open])

  // Global Cmd/Ctrl+J shortcut and ⌘K "ask copilot" custom event listener.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'j') {
        e.preventDefault()
        setOpen((v) => !v)
      }
    }
    const onAsk = (e: Event) => {
      const q = (e as CustomEvent<string>).detail
      setOpen(true)
      if (q) setInput(q)
    }
    window.addEventListener('keydown', onKey)
    window.addEventListener('dashbord:copilot-ask', onAsk)
    return () => {
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('dashbord:copilot-ask', onAsk)
    }
  }, [])

  // Track active page context on hash changes.
  useEffect(() => {
    const syncCtx = () => setPageCtx(detectPageContext())
    syncCtx()
    window.addEventListener('hashchange', syncCtx)
    return () => window.removeEventListener('hashchange', syncCtx)
  }, [])

  const loadSessions = useCallback(async () => {
    try {
      const r = await api<{ sessions: CopilotSession[] }>('/api/copilot/sessions')
      const list = r.sessions || []
      setSessions(list)
      if (!activeId && list.length > 0) setActiveId(list[0].id)
    } catch {
      // ignore if unauthenticated
    }
  }, [activeId])

  useEffect(() => {
    if (open) void loadSessions()
  }, [open, loadSessions])

  useEffect(() => {
    if (!open || !activeId) return
    api<{ messages: CopilotMessage[] }>(`/api/copilot/sessions/${activeId}/messages`)
      .then((r) => setMessages(r.messages || []))
      .catch(() => {})
  }, [open, activeId])

  useEffect(() => {
    endRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [messages, streamDraft])

  const newSession = async () => {
    const s = await api<CopilotSession>('/api/copilot/sessions', { method: 'POST', body: JSON.stringify({ title: '新对话' }) })
    setSessions((prev) => [s, ...prev])
    setActiveId(s.id)
    setMessages([])
  }

  const deleteSession = async (id: string) => {
    await api(`/api/copilot/sessions/${id}`, { method: 'DELETE' })
    setSessions((prev) => prev.filter((s) => s.id !== id))
    if (activeId === id) {
      setActiveId('')
      setMessages([])
    }
  }

  const send = async () => {
    const text = input.trim()
    if (!text || streaming) return
    let sid = activeId
    if (!sid) {
      const s = await api<CopilotSession>('/api/copilot/sessions', { method: 'POST', body: JSON.stringify({ title: text.slice(0, 24) }) })
      setSessions((prev) => [s, ...prev])
      setActiveId(s.id)
      sid = s.id
    }
    setInput('')
    setStreaming(true)
    setStatusText('正在连接工作台副驾驶…')
    setStreamDraft('')
    setStreamTraces([])
    setMessages((prev) => [...prev, { id: 'tmp-' + Date.now(), role: 'user', content: text }])

    const ctrl = new AbortController()
    abortRef.current = ctrl
    try {
      const resp = await fetch(`/api/copilot/sessions/${sid}/chat`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ message: text, context: pageCtx }),
        signal: ctrl.signal,
      })
      if (!resp.ok || !resp.body) {
        const errBody = await resp.text()
        setMessages((prev) => [...prev, { id: 'err-' + Date.now(), role: 'assistant', content: `请求失败：${errBody}` }])
        return
      }
      const reader = resp.body.getReader()
      const dec = new TextDecoder()
      let buf = ''
      let curEvent = ''
      while (true) {
        const { done, value } = await reader.read()
        if (done) break
        buf += dec.decode(value, { stream: true })
        const lines = buf.split('\n')
        buf = lines.pop() || ''
        for (const rawLine of lines) {
          const line = rawLine.trim()
          if (line.startsWith('event:')) {
            curEvent = line.slice(6).trim()
          } else if (line.startsWith('data:')) {
            const payload = JSON.parse(line.slice(5).trim())
            if (curEvent === 'status') setStatusText(payload.message || '')
            else if (curEvent === 'trace') setStreamTraces((prev) => [...prev, payload])
            else if (curEvent === 'delta') setStreamDraft((prev) => prev + (payload.text || ''))
            else if (curEvent === 'done') {
              const am: CopilotMessage = payload.assistant_message
              setMessages((prev) => [...prev.filter((m) => !m.id.startsWith('tmp-')), payload.user_message, am])
              if (am.proposed_actions?.length) {
                const initSel: Record<string, boolean> = {}
                am.proposed_actions.forEach((a) => (initSel[a.id] = true))
                setSelectedActionIds((prev) => ({ ...prev, ...initSel }))
              }
              setStreamDraft('')
              setStreamTraces([])
              void loadSessions()
            } else if (curEvent === 'error') {
              setMessages((prev) => [...prev, { id: 'err-' + Date.now(), role: 'assistant', content: `错误：${payload.message}` }])
            }
          }
        }
      }
    } catch (e: any) {
      if (e?.name !== 'AbortError') {
        setMessages((prev) => [...prev, { id: 'err-' + Date.now(), role: 'assistant', content: `中断：${e?.message || e}` }])
      }
    } finally {
      setStreaming(false)
      setStatusText('')
      abortRef.current = null
    }
  }

  const executeActions = async (msg: CopilotMessage) => {
    const picked = (msg.proposed_actions || []).filter((a) => a.status === 'pending' && selectedActionIds[a.id])
    if (!picked.length) return
    setExecutingMsgId(msg.id)
    try {
      const r = await api<{ actions: ProposedAction[] }>(`/api/copilot/messages/${msg.id}/actions/execute`, {
        method: 'POST',
        body: JSON.stringify({ actions: picked.map((a) => ({ id: a.id })) }),
      })
      setMessages((prev) => prev.map((m) => (m.id === msg.id ? { ...m, proposed_actions: r.actions } : m)))
    } finally {
      setExecutingMsgId('')
    }
  }

  const saveAnswerAsNote = async (msg: CopilotMessage) => {
    const title = `副驾驶整理 · ${new Date().toLocaleDateString()}`
    const refs = (msg.citations || []).map((c) => `- ${c.label}`).join('\n')
    const markdown = refs ? `${msg.content}\n\n---\n### 引用来源\n${refs}` : msg.content
    await api('/api/notes', { method: 'POST', body: JSON.stringify({ title, content: markdown }) })
    setSavedNoteMsgId(msg.id)
    setTimeout(() => setSavedNoteMsgId(''), 2200)
  }

  if (!open) {
    return (
      <button
        type="button"
        onClick={() => setOpen(true)}
        title="打开全域知识副驾驶 (⌘J)"
        className="fixed right-4 bottom-20 z-30 flex h-10 w-10 items-center justify-center rounded-full border border-hairline bg-surface shadow-md transition-transform hover:scale-105"
      >
        <Sparkles className="h-4 w-4 text-primary" />
      </button>
    )
  }

  return (
    <aside
      aria-label="全域知识副驾驶"
      className="fixed top-0 right-0 bottom-0 z-40 flex w-[380px] max-w-full flex-col border-l border-hairline bg-surface shadow-xl"
    >
      {/* Header */}
      <div className="flex items-center justify-between border-b border-hairline px-3 py-2.5">
        <div className="flex items-center gap-2 font-medium text-ink">
          <Sparkles className="h-4 w-4 text-primary" />
          <span className="text-[13px]">全域知识副驾驶</span>
          <span className="rounded bg-canvas px-1.5 py-0.5 text-[10px] text-muted">⌘J</span>
        </div>
        <div className="flex items-center gap-1">
          <button type="button" onClick={newSession} title="新对话" className="ui-btn ui-btn-ghost h-7 w-7 p-0">
            <MessageSquarePlus className="h-3.5 w-3.5" />
          </button>
          {activeId && (
            <button type="button" onClick={() => deleteSession(activeId)} title="删除当前会话" className="ui-btn ui-btn-ghost h-7 w-7 p-0 text-muted hover:text-tone-err">
              <Trash2 className="h-3.5 w-3.5" />
            </button>
          )}
          <button type="button" onClick={() => setOpen(false)} title="收起" className="ui-btn ui-btn-ghost h-7 w-7 p-0">
            <X className="h-4 w-4" />
          </button>
        </div>
      </div>

      {/* 宿主仅发布版本化事件，当前笔记负责检索、授权与写入；不转交副驾驶的历史或隐式扩大范围。 */}
      {pageCtx?.module === 'notes' && (
        <button type="button" className="ui-btn mx-3 my-2 justify-center" disabled={streaming} onClick={() => {
          window.dispatchEvent(new CustomEvent('notes:ask.v1', { detail: { id: pageCtx.id, question: input.trim() } }))
          setOpen(false)
        }}>
          <Sparkles className="h-3.5 w-3.5 text-primary" /> 选择笔记范围并预览资料
        </button>
      )}

      {/* Session switcher */}
      {sessions.length > 1 && (
        <div className="flex gap-1 overflow-x-auto border-b border-hairline-soft px-2.5 py-1.5">
          {sessions.slice(0, 8).map((s) => (
            <button
              key={s.id}
              type="button"
              onClick={() => setActiveId(s.id)}
              className={`shrink-0 rounded-full px-2.5 py-0.5 text-[11px] ${
                s.id === activeId ? 'bg-primary/15 font-medium text-ink' : 'bg-canvas text-muted hover:text-ink'
              }`}
            >
              {s.title}
            </button>
          ))}
        </div>
      )}

      {/* Messages */}
      <div className="flex-1 space-y-3 overflow-y-auto px-3 py-3 text-[13px]">
        {messages.length === 0 && !streaming && (
          <div className="space-y-3 py-6 text-center text-[12px] text-muted">
            <div>跨 18 个模块只读检索、追查关联并生成可确认的操作清单。</div>
            <div>加密笔记与排除 AI 笔记在任何情况下均不会读取。</div>
            <div className="flex flex-wrap justify-center gap-1.5 pt-2">
              {['总结今天待办与日程安排', '检索近期未读高价值文章', '梳理当前项目的关联笔记与任务'].map((q) => (
                <button
                  key={q}
                  type="button"
                  onClick={() => setInput(q)}
                  className="rounded-full border border-hairline bg-canvas px-2.5 py-1 text-[11px] text-ink hover:bg-surface-strong"
                >
                  {q}
                </button>
              ))}
            </div>
          </div>
        )}
        {messages.map((m) => (
          <div key={m.id} className={m.role === 'user' ? 'flex justify-end' : 'space-y-2'}>
            {m.role === 'user' ? (
              <div className="max-w-[85%] rounded-2xl bg-primary/15 px-3 py-2 text-ink whitespace-pre-wrap">{m.content}</div>
            ) : (
              <div className="space-y-2 rounded-xl border border-hairline-soft bg-canvas/60 p-3">
                {m.traces && m.traces.length > 0 && (
                  <details className="text-[11px] text-muted">
                    <summary className="cursor-pointer select-none">探索轨迹 · {m.traces.length} 步</summary>
                    <div className="mt-1 space-y-0.5 pl-2 font-mono">
                      {m.traces.map((tr, idx) => (
                        <div key={idx}>
                          {tr.tool} ({tr.duration_ms}ms) — {tr.summary}
                        </div>
                      ))}
                    </div>
                  </details>
                )}
                <div className="whitespace-pre-wrap leading-relaxed text-ink">{m.content}</div>
                <div className="flex items-center justify-end pt-1">
                  <button
                    type="button"
                    onClick={() => void saveAnswerAsNote(m)}
                    className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted hover:bg-surface hover:text-ink"
                  >
                    {savedNoteMsgId === m.id ? <Check className="h-3 w-3 text-tone-ok" /> : <BookmarkPlus className="h-3 w-3" />}
                    {savedNoteMsgId === m.id ? '已存为笔记' : '存为笔记'}
                  </button>
                </div>
                {m.citations && m.citations.length > 0 && (
                  <div className="flex flex-wrap gap-1 pt-1">
                    {m.citations.map((c) => (
                      <button
                        key={`${c.entity.module}:${c.entity.type}:${c.entity.id}`}
                        type="button"
                        onClick={() => openLink(c.link)}
                        className="rounded-md border border-hairline bg-surface px-2 py-0.5 text-[11px] text-tone-info hover:underline"
                      >
                        {c.label}
                      </button>
                    ))}
                  </div>
                )}
                {m.proposed_actions && m.proposed_actions.length > 0 && (
                  <div className="space-y-2 rounded-lg border border-hairline bg-surface p-2.5">
                    <div className="text-[11px] font-semibold text-ink">待确认写操作清单</div>
                    {m.proposed_actions.map((a) => (
                      <label key={a.id} className="flex items-start gap-2 text-[12px]">
                        {a.status === 'executed' ? (
                          <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 shrink-0 text-tone-ok" />
                        ) : (
                          <input
                            type="checkbox"
                            checked={!!selectedActionIds[a.id]}
                            disabled={a.status !== 'pending'}
                            onChange={(e) => setSelectedActionIds((p) => ({ ...p, [a.id]: e.target.checked }))}
                            className="mt-0.5"
                          />
                        )}
                        <span className="min-w-0 flex-1">
                          <span className="font-medium text-ink">{a.title}</span>
                          <span className="ml-1.5 font-mono text-[10px] text-muted">{a.tool}</span>
                          {a.error && <span className="block text-[11px] text-tone-err">{a.error}</span>}
                        </span>
                      </label>
                    ))}
                    {m.proposed_actions.some((a) => a.status === 'pending') && (
                      <button
                        type="button"
                        disabled={executingMsgId === m.id}
                        onClick={() => executeActions(m)}
                        className="ui-btn ui-btn-primary h-7 text-[12px]"
                      >
                        {executingMsgId === m.id ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Check className="h-3.5 w-3.5" />}
                        确认执行所选动作
                      </button>
                    )}
                  </div>
                )}
              </div>
            )}
          </div>
        ))}
        {streaming && (
          <div className="space-y-1.5 rounded-xl border border-hairline-soft bg-canvas/60 p-3">
            <div className="flex items-center gap-1.5 text-[11px] text-muted">
              <Loader2 className="h-3 w-3 animate-spin" />
              <span>{statusText || '思考中…'}</span>
            </div>
            {streamTraces.length > 0 && (
              <div className="space-y-0.5 font-mono text-[10px] text-muted">
                {streamTraces.map((tr, i) => (
                  <div key={i}>
                    {tr.tool} — {tr.summary}
                  </div>
                ))}
              </div>
            )}
            {streamDraft && <div className="whitespace-pre-wrap text-ink">{streamDraft}</div>}
          </div>
        )}
        <div ref={endRef} />
      </div>

      {/* Composer */}
      <div className="border-t border-hairline p-2.5 space-y-2">
        {pageCtx && (
          <div className="flex items-center justify-between rounded-md bg-canvas px-2 py-1 text-[11px] text-muted">
            <span className="truncate">
              当前上下文：{pageCtx.module}/{pageCtx.type} ({pageCtx.id.slice(0, 12)})
            </span>
            <button type="button" onClick={() => setPageCtx(null)} className="ml-1 hover:text-ink">
              <X className="h-3 w-3" />
            </button>
          </div>
        )}
        <div className="flex items-end gap-1.5">
          <textarea
            value={input}
            onChange={(e) => setInput(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.shiftKey) {
                e.preventDefault()
                void send()
              }
            }}
            rows={2}
            placeholder="提问工作台任何笔记、项目、日程、书籍…"
            className="ui-input flex-1 resize-none text-[13px]"
          />
          {streaming ? (
            <button type="button" onClick={() => abortRef.current?.abort()} className="ui-btn h-9 px-2.5 text-tone-err">
              <Square className="h-3.5 w-3.5" />
            </button>
          ) : (
            <button type="button" disabled={!input.trim()} onClick={() => void send()} className="ui-btn ui-btn-primary h-9 px-2.5">
              <Send className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
      </div>
    </aside>
  )
}
