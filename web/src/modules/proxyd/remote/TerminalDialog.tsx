import { useEffect, useRef, useState } from 'react'
import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { RefreshCw, SquareTerminal, X } from 'lucide-react'
import { wsUrl } from '../../../api'
import { Pill } from '../../../ui/kit'
import { BASE } from '../shared'

const THEME = {
  background: '#ffffff',
  foreground: '#1d2128',
  cursor: '#0f1115',
  cursorAccent: '#ffffff',
  selectionBackground: '#1f5fd62e',
  black: '#0f1115',
  red: '#d02c3b',
  green: '#12805c',
  yellow: '#b86e00',
  blue: '#1f5fd6',
  magenta: '#7c3aed',
  cyan: '#0e7490',
  white: '#69707a',
  brightBlack: '#69707a',
  brightRed: '#e5484d',
  brightGreen: '#1a9b70',
  brightYellow: '#d68a00',
  brightBlue: '#3b7bf0',
  brightMagenta: '#8b5cf6',
  brightCyan: '#0891b2',
  brightWhite: '#3b4149',
}

type Status = 'connecting' | 'connected' | 'closed'

/**
 * proxyd's browser terminal: a shell on the proxyd host as the configured session user.
 * Keyboard input and output are binary frames; text frames carry resize (out) or errors (in).
 * `command`, when given, is typed once the shell is up (e.g. `proxyd ssh nas`).
 */
export function TerminalDialog({ title, command, onClose }: { title: string; command?: string; onClose: () => void }) {
  const box = useRef<HTMLDivElement | null>(null)
  const [status, setStatus] = useState<Status>('connecting')
  const [error, setError] = useState('')
  const [seq, setSeq] = useState(0)
  // No Esc-to-close: Esc belongs to the shell (vim, readline); the × button closes the terminal.

  useEffect(() => {
    if (!box.current) return
    setStatus('connecting')
    setError('')
    const term = new XTerm({ cursorBlink: true, fontSize: 13, lineHeight: 1.2, fontFamily: '"JetBrains Mono", "SF Mono", Menlo, monospace', theme: THEME })
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(box.current)
    fit.fit()
    term.focus()

    const ws = new WebSocket(wsUrl(`${BASE}/remote/terminal?cols=${term.cols}&rows=${term.rows}`))
    ws.binaryType = 'arraybuffer'
    const enc = new TextEncoder()
    let sentCommand = false

    const resize = () => {
      try {
        fit.fit()
        if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }))
      } catch {
        // layout not ready
      }
    }
    ws.onopen = () => {
      setStatus('connected')
      resize()
    }
    ws.onmessage = (ev) => {
      if (typeof ev.data === 'string') {
        try {
          const msg = JSON.parse(ev.data)
          if (msg.type === 'error') {
            setError(msg.message || '终端启动失败')
            term.writeln(`\r\n\x1b[31m${msg.message || '终端启动失败'}\x1b[0m`)
          }
        } catch {
          term.write(ev.data)
        }
        return
      }
      term.write(new Uint8Array(ev.data))
      if (command && !sentCommand) {
        sentCommand = true
        ws.send(enc.encode(command + '\r'))
      }
    }
    ws.onclose = (ev) => {
      setStatus('closed')
      if (ev.code === 1006 && !sentCommand) setError((e) => e || '无法建立终端连接：请确认 proxyd 已开启 Web 终端')
      term.writeln('\r\n\x1b[90m[会话已结束]\x1b[0m')
    }
    const sub = term.onData((d) => ws.readyState === WebSocket.OPEN && ws.send(enc.encode(d)))
    const ro = new ResizeObserver(resize)
    ro.observe(box.current)
    return () => {
      ro.disconnect()
      sub.dispose()
      ws.close()
      term.dispose()
    }
  }, [seq, command])

  return (
    <div className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-4">
      <div role="dialog" aria-modal="true" aria-label={title} className="flex h-[82vh] w-full max-w-5xl flex-col overflow-hidden rounded-[10px] bg-canvas shadow-2xl">
        <div className="flex items-center justify-between gap-3 border-b border-hairline px-4 py-2.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <SquareTerminal className="h-4 w-4 shrink-0 text-muted" />
            <span className="truncate text-sm font-semibold text-ink">{title}</span>
            {command && <code className="hidden truncate font-mono text-[12px] text-muted sm:inline">{command}</code>}
            <Pill tone={status === 'connected' ? 'ok' : status === 'connecting' ? 'warn' : 'neutral'} dot>
              {status === 'connected' ? '已连接' : status === 'connecting' ? '连接中' : '已结束'}
            </Pill>
          </div>
          <div className="flex items-center gap-1">
            {status === 'closed' && (
              <button type="button" onClick={() => setSeq((n) => n + 1)} className="ui-btn h-7 px-2.5 text-[12px]">
                <RefreshCw className="h-3 w-3" /> 重新连接
              </button>
            )}
            <button type="button" aria-label="关闭终端" onClick={onClose} className="ui-icon-btn">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>
        {error && <div className="border-b border-hairline-soft bg-tone-error-soft px-4 py-2 text-[12px] text-tone-error">{error}</div>}
        <div ref={box} className="min-h-0 flex-1 overflow-hidden px-3 py-2" />
      </div>
    </div>
  )
}
