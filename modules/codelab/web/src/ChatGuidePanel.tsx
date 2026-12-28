import { useCallback, useEffect, useRef, useState } from 'react'
import { ChevronDown, ChevronRight, FileCode2, Layers, Loader2, Plus, Send, Sparkles, Square, Trash2, X } from 'lucide-react'
import { Markdown, Tag, useShell } from './runtime'
import {
  codelabApi,
  type ChatScope,
  type CodelabChatMessage,
  type CodelabChatSession,
  type CodelabQA,
  type ExploreStatus,
  type ExploreTrace,
} from './api'

/** Multi-turn, repo-aware streaming AI guide panel with clickable code citations and legacy Q&A archive. */
export function ChatGuidePanel({
  repoId,
  repoName,
  curFile,
  selectionRange,
  enclosingSymbol,
  draftRequest,
  onClearDraftRequest,
  legacyQAs,
  onDeleteLegacyQA,
  onOpenCode,
  onMakeCard,
  rev,
}: {
  repoId: string
  repoName: string
  curFile: string
  selectionRange: { from: number; to: number } | null
  enclosingSymbol?: string
  draftRequest?: { prompt: string; scope: ChatScope; nonce: number } | null
  onClearDraftRequest?: () => void
  legacyQAs: CodelabQA[]
  onDeleteLegacyQA: (id: string) => Promise<void>
  onOpenCode: (file: string, line?: number, endLine?: number) => void
  onMakeCard?: (title: string, text: string) => void
  rev: number
}) {
  const { notify, confirm } = useShell()
  const [sessions, setSessions] = useState<CodelabChatSession[]>([])
  const [activeId, setActiveId] = useState('')
  const [messages, setMessages] = useState<CodelabChatMessage[]>([])
  const [input, setInput] = useState('')
  const [scopeOverride, setScopeOverride] = useState<ChatScope | null>(null)
  const [useWholeRepo, setUseWholeRepo] = useState(true)

  const [streaming, setStreaming] = useState(false)
  const [streamStatus, setStreamStatus] = useState<ExploreStatus | null>(null)
  const [streamTraces, setStreamTraces] = useState<ExploreTrace[]>([])
  const [streamText, setStreamText] = useState('')
  const [expandedTraces, setExpandedTraces] = useState<Record<string, boolean>>({})
  const [showLegacy, setShowLegacy] = useState(false)

  const abortRef = useRef<AbortController | null>(null)
  const bottomRef = useRef<HTMLDivElement | null>(null)

  const loadSessions = useCallback(async () => {
    try {
      const res = await codelabApi.listChats(repoId)
      const list = res.items || []
      setSessions(list)
      setActiveId((prev) => (prev && list.some((s) => s.id === prev) ? prev : list[0]?.id || ''))
    } catch {
      // ignore
    }
  }, [repoId])

  useEffect(() => {
    void loadSessions()
  }, [loadSessions, rev])

  const streamingRef = useRef(false)
  useEffect(() => {
    streamingRef.current = streaming
  }, [streaming])

  useEffect(() => {
    if (!activeId) {
      setMessages([])
      return
    }
    if (streamingRef.current) return
    let stale = false
    codelabApi
      .listChatMessages(activeId)
      .then((res) => {
        if (!stale && !streamingRef.current) setMessages(res.items || [])
      })
      .catch(() => {})
    return () => {
      stale = true
    }
  }, [activeId, rev])

  // Apply external "追问 AI" trigger (e.g. from RouteStepBar).
  useEffect(() => {
    if (!draftRequest) return
    setScopeOverride(draftRequest.scope)
    setUseWholeRepo(false)
    if (draftRequest.prompt) setInput(draftRequest.prompt)
    onClearDraftRequest?.()
  }, [draftRequest, onClearDraftRequest])

  // Auto-attach selection when user selects lines in the editor.
  useEffect(() => {
    if (selectionRange && curFile) {
      setScopeOverride(null)
      setUseWholeRepo(false)
    }
  }, [selectionRange, curFile])

  useEffect(() => () => abortRef.current?.abort(), [])

  const effectiveScope: ChatScope = (() => {
    if (useWholeRepo) return { mode: 'repo' }
    if (scopeOverride) return scopeOverride
    if (selectionRange && curFile) {
      return {
        mode: 'selection',
        file: curFile,
        start_line: selectionRange.from,
        end_line: selectionRange.to,
        symbol: enclosingSymbol,
      }
    }
    if (curFile) return { mode: 'file', file: curFile }
    return { mode: 'repo' }
  })()

  const scopeLabel = (() => {
    if (effectiveScope.mode === 'repo') return '全仓视角'
    if (effectiveScope.mode === 'route_step') {
      return `路线第 ${(effectiveScope.step_index ?? 0) + 1} 步 · ${effectiveScope.step_title || effectiveScope.file?.split('/').pop()}`
    }
    if (effectiveScope.mode === 'selection' && effectiveScope.file) {
      const ln =
        effectiveScope.end_line && effectiveScope.end_line > (effectiveScope.start_line || 0)
          ? `${effectiveScope.start_line}-${effectiveScope.end_line}`
          : `${effectiveScope.start_line}`
      return `${effectiveScope.file.split('/').pop()}:${ln}${effectiveScope.symbol ? ` · ${effectiveScope.symbol}` : ''}`
    }
    return `当前文件 · ${effectiveScope.file?.split('/').pop() || ''}`
  })()

  const createNewSession = async () => {
    try {
      const sess = await codelabApi.createChat(repoId)
      setSessions((prev) => [sess, ...prev])
      setActiveId(sess.id)
      setMessages([])
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '新建对话失败', true)
    }
  }

  const send = async (textOverride?: string, explicitScope?: ChatScope) => {
    const content = (textOverride ?? input).trim()
    if (!content || streaming) return
    const scopeToUse = explicitScope ?? effectiveScope
    setInput('')

    streamingRef.current = true
    setStreaming(true)
    let sid = activeId
    if (!sid) {
      try {
        const sess = await codelabApi.createChat(repoId)
        setSessions((prev) => [sess, ...prev])
        setActiveId(sess.id)
        sid = sess.id
      } catch (e: unknown) {
        streamingRef.current = false
        setStreaming(false)
        notify(e instanceof Error ? e.message : '创建对话失败', true)
        return
      }
    }

    const optimisticUser: CodelabChatMessage = {
      id: `tmp-${Date.now()}`,
      session_id: sid,
      repo_id: repoId,
      role: 'user',
      content,
      scope: scopeToUse,
      created_at: Math.floor(Date.now() / 1000),
    }
    setMessages((prev) => [...prev, optimisticUser])
    setStreamStatus({ phase: 'profiling', message: '准备理解仓库上下文…' })
    setStreamTraces([])
    setStreamText('')

    abortRef.current?.abort()
    const ac = new AbortController()
    abortRef.current = ac

    try {
      const res = await codelabApi.sendChatMessageStream(
        sid,
        { content, scope: scopeToUse },
        {
          signal: ac.signal,
          onStatus: setStreamStatus,
          onTrace: (tr) => setStreamTraces((prev) => [...prev, tr]),
          onDelta: (chunk) => setStreamText((prev) => prev + chunk),
        },
      )
      setSessions((prev) => [res.session, ...prev.filter((s) => s.id !== res.session.id)])
      setMessages((prev) => [...prev.filter((m) => m.id !== optimisticUser.id), res.user_message, res.assistant_message])
      setTimeout(() => bottomRef.current?.scrollIntoView({ behavior: 'smooth' }), 60)
    } catch (e: unknown) {
      if ((e as { name?: string })?.name !== 'AbortError') {
        notify(e instanceof Error ? e.message : '发送失败', true)
      }
      // Reload persisted messages so user turn is accurate if aborted mid-stream.
      codelabApi
        .listChatMessages(sid)
        .then((r) => setMessages(r.items || []))
        .catch(() => {})
    } finally {
      if (abortRef.current === ac) abortRef.current = null
      streamingRef.current = false
      setStreaming(false)
      setStreamStatus(null)
      setStreamTraces([])
      setStreamText('')
    }
  }

  return (
    <div className="flex h-full min-h-0 flex-col gap-2.5">
      {/* Session Header */}
      <div className="flex shrink-0 items-center gap-1.5">
        <select
          value={activeId}
          onChange={(e) => setActiveId(e.target.value)}
          disabled={streaming || sessions.length === 0}
          aria-label="选择领读会话"
          className="ui-input ui-input-sm min-w-0 flex-1 text-[12px]"
        >
          {sessions.length === 0 ? (
            <option value="">新对话（发送消息自动创建）</option>
          ) : (
            sessions.map((s) => (
              <option key={s.id} value={s.id}>
                {s.title || '新对话'}
              </option>
            ))
          )}
        </select>
        <button type="button" disabled={streaming} onClick={() => void createNewSession()} title="新建领读对话" className="ui-btn ui-btn-sm shrink-0">
          <Plus className="h-3.5 w-3.5" /> 新对话
        </button>
        {activeId && (
          <button
            type="button"
            disabled={streaming}
            aria-label="删除当前会话"
            onClick={() => {
              const cur = sessions.find((s) => s.id === activeId)
              confirm({
                title: `删除对话「${cur?.title || '新对话'}」？`,
                description: '该对话中的所有消息将被永久删除并同步到其他设备。',
                confirmLabel: '删除对话',
                danger: true,
                onConfirm: async () => {
                  await codelabApi.deleteChat(activeId)
                  setActiveId('')
                  await loadSessions()
                },
              })
            }}
            className="ui-icon-btn h-7 w-7 shrink-0 text-muted hover:text-tone-error"
          >
            <Trash2 className="h-3.5 w-3.5" />
          </button>
        )}
      </div>

      {/* Message List */}
      <div className="min-h-0 flex-1 space-y-3 overflow-y-auto pr-0.5">
        {messages.length === 0 && !streaming && (
          <div className="space-y-2.5 rounded-xl border border-dashed border-hairline bg-canvas/60 p-4 text-center text-[12px] text-muted">
            <Sparkles className="mx-auto h-5 w-5 text-accent" />
            <div className="font-medium text-ink">全仓多轮 AI 领读</div>
            <div className="leading-relaxed">支持跨文件追问架构与调用链，AI 会按需查阅源码并给出可点击跳转的代码引用。</div>
            <div className="flex flex-wrap justify-center gap-1.5 pt-1">
              {['这个仓库的核心主流程是什么？', '各核心模块之间是如何通信协作的？', '核心数据模型和持久化是怎么设计的？'].map((q) => (
                <button
                  key={q}
                  type="button"
                  onClick={() => {
                    setUseWholeRepo(true)
                    void send(q, { mode: 'repo' })
                  }}
                  className="rounded-md border border-hairline-soft bg-surface px-2 py-1 text-[11px] text-ink transition hover:border-accent/50 hover:text-accent"
                >
                  {q}
                </button>
              ))}
            </div>
          </div>
        )}

        {messages.map((msg) => {
          const traceOpen = Boolean(expandedTraces[msg.id])
          if (msg.role === 'user') {
            return (
              <div key={msg.id} className="space-y-1 rounded-xl bg-accent/10 px-3 py-2.5 text-[13px] text-ink">
                {msg.scope && msg.scope.mode !== 'repo' && msg.scope.file && (
                  <div className="flex items-center gap-1 text-[11px] text-accent">
                    <FileCode2 className="h-3 w-3" />
                    <span className="truncate font-mono">
                      {msg.scope.file}
                      {msg.scope.start_line ? `:${msg.scope.start_line}${msg.scope.end_line && msg.scope.end_line > msg.scope.start_line ? `-${msg.scope.end_line}` : ''}` : ''}
                    </span>
                  </div>
                )}
                <div className="whitespace-pre-wrap leading-relaxed">{msg.content}</div>
              </div>
            )
          }

          return (
            <div key={msg.id} className="ui-card space-y-2.5 p-3.5 text-[13px]">
              {msg.trace_summary && msg.trace_summary.length > 0 && (
                <div>
                  <button
                    type="button"
                    onClick={() => setExpandedTraces((p) => ({ ...p, [msg.id]: !p[msg.id] }))}
                    className="flex items-center gap-1 text-[11px] text-muted hover:text-ink"
                  >
                    {traceOpen ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
                    <span>AI 查阅了 {msg.trace_summary.length} 处源码上下文</span>
                  </button>
                  {traceOpen && (
                    <div className="mt-1.5 flex flex-wrap gap-1 rounded-lg bg-surface p-2">
                      {msg.trace_summary.map((tr, i) => (
                        <span key={`${tr.target}-${i}`} title={tr.summary} className="rounded bg-canvas px-1.5 py-0.5 font-mono text-[10.5px] text-muted">
                          {tr.action}: {tr.target}
                        </span>
                      ))}
                    </div>
                  )}
                </div>
              )}

              <Markdown text={msg.content} />

              {msg.citations && msg.citations.length > 0 && (
                <div className="flex flex-wrap items-center gap-1.5 border-t border-hairline-soft pt-2">
                  <span className="text-[11px] text-muted">跳转源码：</span>
                  {msg.citations.map((cit) => (
                    <button
                      key={`${cit.path}:${cit.start_line}-${cit.end_line || 0}`}
                      type="button"
                      onClick={() => onOpenCode(cit.path, cit.start_line, cit.end_line)}
                      className="rounded border border-hairline-soft bg-surface px-1.5 py-0.5 font-mono text-[11px] text-primary transition hover:border-accent/50 hover:bg-accent/5"
                    >
                      {cit.label || `${cit.path}:${cit.start_line}`}
                    </button>
                  ))}
                </div>
              )}

              {onMakeCard && (
                <div className="flex justify-end pt-0.5">
                  <button
                    type="button"
                    onClick={() => onMakeCard(`${repoName} · 领读笔记`, msg.content)}
                    className="ui-btn ui-btn-sm ui-btn-ghost text-muted hover:text-ink"
                  >
                    <Layers className="h-3 w-3" /> 存为知识卡片
                  </button>
                </div>
              )}
            </div>
          )
        })}

        {/* Streaming Bubble */}
        {streaming && (
          <div className="ui-card space-y-2 border-accent/30 p-3.5 text-[13px]">
            <div className="flex items-center gap-2 text-[12px] font-medium text-accent">
              <Loader2 className="h-3.5 w-3.5 animate-spin" />
              <span>{streamStatus?.message || '正在思考与查阅源码…'}</span>
            </div>
            {streamTraces.length > 0 && (
              <div className="flex flex-wrap gap-1">
                {streamTraces.map((tr, i) => (
                  <span key={`${tr.target}-${i}`} className="rounded bg-surface px-1.5 py-0.5 font-mono text-[10.5px] text-muted">
                    {tr.action}: {tr.target}
                  </span>
                ))}
              </div>
            )}
            {streamText && <Markdown text={streamText} />}
          </div>
        )}

        {/* Legacy single-turn Q&A archive (read/delete/card compatible) */}
        {legacyQAs.length > 0 && (
          <div className="border-t border-hairline-soft pt-2.5">
            <button
              type="button"
              onClick={() => setShowLegacy((v) => !v)}
              className="flex w-full items-center justify-between text-[12px] text-muted hover:text-ink"
            >
              <span className="flex items-center gap-1">
                {showLegacy ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                历史单轮问答（{legacyQAs.length} 条）
              </span>
            </button>
            {showLegacy && (
              <div className="mt-2 space-y-2">
                {legacyQAs.map((q) => (
                  <div key={q.id} className="ui-card space-y-2 p-3 text-[12.5px]">
                    <div className="flex items-start justify-between gap-2">
                      <span className="min-w-0 flex-1 font-medium text-primary-ink">{q.question}</span>
                      {onMakeCard && (
                        <button
                          type="button"
                          onClick={() => onMakeCard(`${repoName} · ${q.file}`, `Q: ${q.question}\nA: ${q.answer}`)}
                          className="ui-btn ui-btn-sm ui-btn-ghost shrink-0"
                        >
                          <Layers className="h-3 w-3" />
                        </button>
                      )}
                      <button
                        type="button"
                        aria-label="删除历史问答"
                        onClick={() =>
                          confirm({
                            title: '删除这条历史问答？',
                            description: q.question,
                            confirmLabel: '删除',
                            danger: true,
                            onConfirm: () => onDeleteLegacyQA(q.id),
                          })
                        }
                        className="ui-icon-btn h-6 w-6 shrink-0 hover:text-tone-error"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                    <button
                      type="button"
                      onClick={() => onOpenCode(q.file, q.start_line || 1, q.end_line || undefined)}
                      className="inline-block"
                    >
                      <Tag mono>
                        {q.file}
                        {q.start_line > 0 ? `:${q.start_line}${q.end_line > q.start_line ? `-${q.end_line}` : ''}` : ''}
                      </Tag>
                    </button>
                    <Markdown text={q.answer} />
                  </div>
                ))}
              </div>
            )}
          </div>
        )}

        <div ref={bottomRef} />
      </div>

      {/* Scope Pill + Input Form */}
      <div className="shrink-0 space-y-1.5 border-t border-hairline-soft pt-2">
        <div className="flex flex-wrap items-center gap-1.5 text-[11.5px]">
          <span className="inline-flex items-center gap-1 rounded-md border border-accent/30 bg-accent/10 px-2 py-0.5 font-medium text-accent">
            <span>{scopeLabel}</span>
            {effectiveScope.mode !== 'repo' && (
              <button
                type="button"
                title="切回全仓视角"
                onClick={() => {
                  setScopeOverride(null)
                  setUseWholeRepo(true)
                }}
                className="hover:text-ink"
              >
                <X className="h-3 w-3" />
              </button>
            )}
          </span>
          {effectiveScope.mode === 'repo' && curFile && (
            <button
              type="button"
              onClick={() => {
                setScopeOverride(null)
                setUseWholeRepo(false)
              }}
              className="text-muted hover:text-accent"
            >
              + 附带当前文件
            </button>
          )}
        </div>

        <form
          onSubmit={(e) => {
            e.preventDefault()
            void send()
          }}
          className="flex gap-1.5"
        >
          <input
            value={input}
            onChange={(e) => setInput(e.target.value)}
            placeholder={effectiveScope.mode === 'repo' ? '向全仓 AI 领读提问，支持连续追问…' : `围绕 ${scopeLabel} 提问…`}
            className="ui-input ui-input-sm flex-1"
          />
          {streaming ? (
            <button
              type="button"
              onClick={() => abortRef.current?.abort()}
              aria-label="停止生成"
              className="ui-btn ui-btn-sm shrink-0 text-danger"
            >
              <Square className="h-3.5 w-3.5" /> 停止
            </button>
          ) : (
            <button type="submit" disabled={!input.trim()} aria-label="发送消息" className="ui-btn ui-btn-primary ui-btn-sm shrink-0">
              <Send className="h-3.5 w-3.5" />
            </button>
          )}
        </form>
      </div>
    </div>
  )
}
