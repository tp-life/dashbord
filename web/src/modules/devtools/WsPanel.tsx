import { memo, useMemo, useState } from 'react'
import { ArrowDown, ArrowUp, Bookmark, Copy, Download, Eraser, Radio, Send, Trash2 } from 'lucide-react'
import { formatBytes } from '../../api'
import { useShell } from '../../shell/context'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import { Pill, RowMenu } from '../../ui/kit'
import type { WSFormat } from './api'
import { NameDialog } from './dialogs'
import { useFollow } from './ResponseView'
import { MAX_EVENTS, sessions, type Tab, type WSLogEntry } from './sessions'
import { bytesOf, download, prettyJSON } from './shared'

const FORMATS: [WSFormat, string][] = [
  ['text', '文本'],
  ['json', 'JSON'],
  ['hex', '二进制（Hex）'],
  ['base64', '二进制（Base64）'],
]
const STATE = {
  idle: ['neutral', '未连接'],
  connecting: ['info', '连接中'],
  open: ['ok', '已连接'],
  closing: ['warn', '断开中'],
  closed: ['neutral', '已断开'],
} as const

const hexOf = (b64: string) => [...bytesOf(b64)].map((b) => b.toString(16).padStart(2, '0')).join(' ')
const textOf = (e: WSLogEntry) => (e.binary ? hexOf(e.data || '') : e.data || '')

/** Composer and timeline of a WebSocket request. */
export function WsPanel({ tab }: { tab: Tab }) {
  const { notify } = useShell()
  const { ws, draft, req } = tab
  const [q, setQ] = useState('')
  const [hidePing, setHidePing] = useState(false)
  const [naming, setNaming] = useState(false)
  const needle = q.trim().toLowerCase()
  const shown = useMemo(
    () =>
      ws.log.filter((e) => {
        if (hidePing && (e.type === 'ping' || e.type === 'pong')) return false
        return !needle || `${textOf(e)} ${e.error || ''} ${e.reason || ''}`.toLowerCase().includes(needle)
      }),
    [ws.log, hidePing, needle],
  )
  const { ref, onScroll, follow, setFollow } = useFollow(shown)
  const open = ws.state === 'open'
  const messages = req.ws?.messages || []
  const send = () => open && sessions.wsSend(tab.key, draft.format, draft.data)
  const setMessages = (next: typeof messages) => req.ws && sessions.edit(tab.key, { ...req, ws: { ...req.ws, messages: next } })
  const [tone, label] = STATE[ws.state]

  return (
    <section className="ui-card flex min-h-[420px] flex-1 flex-col overflow-hidden">
      <div className="space-y-2 border-b border-hairline bg-surface p-3 sm:p-4">
        <textarea
          aria-label="要发送的消息"
          rows={3}
          spellCheck={false}
          value={draft.data}
          onChange={(e) => sessions.setDraft(tab.key, { ...draft, data: e.target.value })}
          placeholder={draft.format === 'hex' ? '00 ff 1a' : draft.format === 'json' ? '{"type":"ping"}' : '消息内容，可用 {{变量}}'}
          className="ui-textarea font-mono text-[13px]"
        />
        <div className="flex flex-wrap items-center gap-2">
          <select aria-label="消息格式" value={draft.format} onChange={(e) => sessions.setDraft(tab.key, { ...draft, format: e.target.value as WSFormat })} className="ui-select ui-select-sm w-40">
            {FORMATS.map(([v, l]) => (
              <option key={v} value={v}>
                {l}
              </option>
            ))}
          </select>
          <RowMenu
            icon={Bookmark}
            label="常用消息"
            items={[
              { label: '存为常用消息…', disabled: !draft.data, onClick: () => setNaming(true) },
              ...messages.map((m, i) => ({ label: m.name, separator: i === 0, onClick: () => sessions.setDraft(tab.key, { format: m.format, data: m.data }) })),
              ...messages.map((m, i) => ({ label: `删除「${m.name}」`, icon: Trash2, danger: true, separator: i === 0, onClick: () => setMessages(messages.filter((x) => x.id !== m.id)) })),
            ]}
          />
          <div className="ml-auto flex items-center gap-2">
            <button type="button" disabled={!open} onClick={() => sessions.wsPing(tab.key)} className="ui-btn ui-btn-sm">
              Ping
            </button>
            <button type="button" disabled={!open} title="Ctrl / ⌘ + Enter" onClick={send} className="ui-btn ui-btn-sm ui-btn-primary">
              <Send className="h-3.5 w-3.5" /> 发送
            </button>
          </div>
        </div>
      </div>

      <div className="flex flex-wrap items-center gap-2 border-b border-hairline-soft px-3 py-2 sm:px-4">
        <Pill tone={tone} dot>
          {label}
        </Pill>
        {open && ws.subprotocol && <span className="font-mono text-[12px] text-muted">子协议 {ws.subprotocol}</span>}
        <div className="ml-auto flex flex-wrap items-center gap-1.5">
          <label className="flex cursor-pointer items-center gap-1.5 text-[12px] text-muted">
            <input type="checkbox" checked={hidePing} onChange={(e) => setHidePing(e.target.checked)} /> 隐藏 Ping / Pong
          </label>
          <input value={q} onChange={(e) => setQ(e.target.value)} aria-label="搜索消息" placeholder="搜索消息" className="ui-input ui-input-sm w-32 sm:w-40" />
          <button
            type="button"
            aria-label="导出记录"
            title="导出记录"
            disabled={!ws.log.length}
            onClick={() => download('websocket.ndjson', ws.log.map(({ seq: _, ...e }) => JSON.stringify(e)).join('\n'), 'application/x-ndjson')}
            className="ui-icon-btn h-7 w-7"
          >
            <Download className="h-3.5 w-3.5" />
          </button>
          <button type="button" aria-label="清空记录" title="清空记录" disabled={!ws.log.length} onClick={() => sessions.clearLog(tab.key)} className="ui-icon-btn h-7 w-7">
            <Eraser className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      <div className="relative flex min-h-0 flex-1 flex-col">
        <div ref={ref} onScroll={onScroll} className="max-h-[60vh] min-h-[220px] flex-1 divide-y divide-hairline-soft overflow-auto font-mono text-[12px]">
          {ws.dropped > 0 && (
            <div className="px-4 py-1.5 text-muted">
              只保留最近 {MAX_EVENTS} 条，较早的 {ws.dropped} 条已丢弃
            </div>
          )}
          {shown.length === 0 && (
            <div className="flex flex-col items-center gap-2 py-12 font-sans text-[13px] text-muted">
              <Radio className="h-5 w-5 text-muted-soft" />
              {ws.log.length ? '没有匹配的记录' : '连接后，收发的消息会显示在这里'}
            </div>
          )}
          {shown.map((e) => (
            <LogRow key={e.seq} e={e} onCopy={(t) => copyText(t).then((ok) => notify(ok ? '已复制' : COPY_FAILED, !ok))} />
          ))}
        </div>
        {!follow && (
          <button type="button" onClick={() => setFollow(true)} className="ui-btn ui-btn-sm absolute bottom-3 left-1/2 -translate-x-1/2 shadow-md">
            <ArrowDown className="h-3 w-3" /> 回到最新
          </button>
        )}
      </div>
      {naming && (
        <NameDialog
          title="存为常用消息"
          description="保存请求后会随集合同步。"
          onClose={() => setNaming(false)}
          onSubmit={async (name) => setMessages([...messages, { id: Math.random().toString(36).slice(2, 10), name, ...draft }])}
        />
      )}
    </section>
  )
}

const time = (at: number) => {
  const d = new Date(at)
  return `${d.toLocaleTimeString('zh-CN', { hour12: false })}.${String(d.getMilliseconds()).padStart(3, '0')}`
}

/** One line of the timeline; click to expand long or JSON messages. */
const LogRow = memo(
  function LogRow({ e, onCopy }: { e: WSLogEntry; onCopy: (text: string) => void }) {
    const [expanded, setExpanded] = useState(false)
    if (e.type !== 'message') {
      const line = {
        open: `已连接 · ${e.status || ''} · ${e.duration_ms ?? 0} ms`,
        ping: e.dir === 'out' ? '发送 Ping' : '收到 Ping，已回复 Pong',
        pong: '收到 Pong',
        closed: `连接关闭${e.code ? ` · ${e.code}` : ''}${e.reason ? ` · ${e.reason}` : ''}${e.error ? ` · ${e.error}` : ''}`,
        error: e.error || '出错',
      }[e.type]
      return (
        <div className={`px-4 py-1.5 ${e.type === 'error' ? 'text-tone-error' : 'text-muted'}`}>
          <span className="mr-3 tabular-nums">{time(e.at)}</span>
          <span className="break-words">{line}</span>
          {!!e.missing_vars?.length && <div className="text-tone-warn">未定义的变量：{e.missing_vars.join('、')}</div>}
          {(e.type === 'open' || e.type === 'error') && e.headers && (
            <details className="mt-1">
              <summary className="cursor-pointer">响应头</summary>
              {Object.entries(e.headers).map(([k, v]) => (
                <div key={k} className="break-all pl-3">
                  {k}: {v.join(', ')}
                </div>
              ))}
            </details>
          )}
          {e.type === 'error' && e.data && <pre className="mt-1 whitespace-pre-wrap break-words text-body">{e.data}</pre>}
        </div>
      )
    }
    const text = textOf(e)
    const full = expanded ? (e.binary ? text : prettyJSON(text) ?? text) : text.slice(0, 400)
    return (
      <div className="group flex items-start gap-2 px-4 py-1.5">
        <span className="shrink-0 tabular-nums text-muted">{time(e.at)}</span>
        {e.dir === 'out' ? <ArrowUp aria-label="发送" className="mt-0.5 h-3.5 w-3.5 shrink-0 text-tone-info" /> : <ArrowDown aria-label="收到" className="mt-0.5 h-3.5 w-3.5 shrink-0 text-tone-ok" />}
        <button type="button" onClick={() => !window.getSelection()?.toString() && setExpanded((v) => !v)} className={`min-w-0 flex-1 select-text text-left text-body ${expanded ? 'whitespace-pre-wrap break-words' : 'truncate'}`}>
          {full || '（空消息）'}
        </button>
        <span className="shrink-0 text-muted">
          {e.binary && '二进制 '}
          {formatBytes(e.size || 0)}
        </span>
        <button type="button" aria-label="复制消息" title="复制消息" onClick={() => onCopy(text)} className="ui-icon-btn h-5 w-5 shrink-0">
          <Copy className="h-3 w-3" />
        </button>
      </div>
    )
  },
  (a, b) => a.e === b.e,
)
