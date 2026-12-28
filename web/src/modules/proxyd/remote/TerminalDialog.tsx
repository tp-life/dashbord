import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { RefreshCw, SquareTerminal, X } from 'lucide-react'
import { wsUrl } from '../runtime'
import { useShell } from '../runtime'
import { Pill } from '../runtime'
import { fitTerminal } from '../../../ui/fitTerminal'
import { BASE } from '../shared'

const LIGHT_THEME = {
  background: '#ffffff',
  foreground: '#0f172a',
  cursor: '#3b6cf6',
  cursorAccent: '#ffffff',
  selectionBackground: '#3b6cf62e',
  black: '#0f172a',
  red: '#cf1f3d',
  green: '#057a55',
  yellow: '#b45309',
  blue: '#2563eb',
  magenta: '#7c3aed',
  cyan: '#0e7490',
  white: '#64748b',
  brightBlack: '#64748b',
  brightRed: '#f43f5e',
  brightGreen: '#10b981',
  brightYellow: '#f59e0b',
  brightBlue: '#3b6cf6',
  brightMagenta: '#8b5cf6',
  brightCyan: '#06b6d4',
  brightWhite: '#334155',
}

const DARK_THEME = {
  background: '#11151e',
  foreground: '#e2e8f0',
  cursor: '#5e89ff',
  cursorAccent: '#11151e',
  selectionBackground: '#5e89ff38',
  black: '#0f172a',
  red: '#fb7185',
  green: '#34d399',
  yellow: '#fbbf24',
  blue: '#60a5fa',
  magenta: '#c084fc',
  cyan: '#22d3ee',
  white: '#cbd5e1',
  brightBlack: '#64748b',
  brightRed: '#fda4af',
  brightGreen: '#6ee7b7',
  brightYellow: '#fde68a',
  brightBlue: '#93c5fd',
  brightMagenta: '#d8b4fe',
  brightCyan: '#67e8f9',
  brightWhite: '#f8fafc',
}

type Status = 'connecting' | 'connected' | 'closed'

/**
 * proxyd's browser terminal: a shell on the proxyd host as the configured session user.
 * Keyboard input and output are binary frames; text frames carry resize (out) or errors (in).
 * `command`, when given, is typed once the shell is up (e.g. `proxyd ssh nas`).
 */
export function TerminalDialog({ title, command, onClose }: { title: string; command?: string; onClose: () => void }) {
  const { resolvedTheme } = useShell()
  const box = useRef<HTMLDivElement | null>(null)
  const termRef = useRef<XTerm | null>(null)
  const fitFnRef = useRef<(() => void) | null>(null)
  const [status, setStatus] = useState<Status>('connecting')
  const [error, setError] = useState('')
  const [seq, setSeq] = useState(0)
  // No Esc-to-close: Esc belongs to the shell (vim, readline); the × button closes the terminal.

  const termTheme = resolvedTheme === 'dark' ? DARK_THEME : LIGHT_THEME

  useEffect(() => {
    if (termRef.current) termRef.current.options.theme = termTheme
  }, [termTheme])

  useEffect(() => {
    if (!box.current) return
    setStatus('connecting')
    setError('')
    const term = new XTerm({
      cursorBlink: true,
      fontSize: 13,
      lineHeight: 1.2,
      fontFamily: '"JetBrains Mono", "SF Mono", Menlo, monospace',
      theme: termTheme,
    })
    termRef.current = term
    const fit = new FitAddon()
    term.loadAddon(fit)
    term.open(box.current)
    fitTerminal(term, fit, box.current)
    term.focus()

    const ws = new WebSocket(wsUrl(`${BASE}/remote/terminal?cols=${term.cols}&rows=${term.rows}`))
    ws.binaryType = 'arraybuffer'
    const enc = new TextEncoder()
    let sentCommand = false
    let rafId = 0

    const resize = () => {
      const el = box.current
      if (!el || el.clientWidth === 0 || el.clientHeight === 0) return
      try {
        const res = fitTerminal(term, fit, el)
        if (res && ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: 'resize', cols: res.cols, rows: res.rows }))
        }
      } catch {
        // layout not ready
      }
    }
    const scheduleFit = () => {
      cancelAnimationFrame(rafId)
      rafId = requestAnimationFrame(resize)
    }
    fitFnRef.current = scheduleFit
    scheduleFit()
    const settleTimer = window.setTimeout(scheduleFit, 360)
    document.fonts?.ready?.then(scheduleFit).catch(() => {})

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
    const ro = new ResizeObserver(scheduleFit)
    ro.observe(box.current)
    window.addEventListener('resize', scheduleFit)
    return () => {
      ws.onopen = null
      ws.onmessage = null
      ws.onclose = null
      cancelAnimationFrame(rafId)
      window.clearTimeout(settleTimer)
      ro.disconnect()
      window.removeEventListener('resize', scheduleFit)
      sub.dispose()
      ws.close()
      term.dispose()
      termRef.current = null
      fitFnRef.current = null
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [seq, command])

  return createPortal(
    <div className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-4">
      <div
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onAnimationEnd={() => fitFnRef.current?.()}
        className="flex h-[82dvh] max-h-[calc(100dvh-2rem)] w-full max-w-5xl flex-col overflow-hidden rounded-2xl border border-hairline bg-canvas shadow-2xl"
      >
        <div className="flex shrink-0 items-center justify-between gap-3 border-b border-hairline bg-surface/70 px-4 py-2.5">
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
            <button type="button" aria-label="关闭终端" onClick={onClose} className="ui-icon-btn h-7 w-7 hover:!text-tone-error">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>
        {error && <div className="shrink-0 border-b border-hairline-soft bg-tone-error-soft px-4 py-2 text-[12px] text-tone-error">{error}</div>}
        {/* Out-of-flow inset box so FitAddon & DOM verification measure exact available height. */}
        <div className="relative min-h-0 flex-1 overflow-hidden" style={{ backgroundColor: termTheme.background }}>
          <div ref={box} className="absolute inset-x-3 bottom-3.5 top-2.5 overflow-hidden" />
        </div>
      </div>
    </div>,
    document.body,
  )
}
