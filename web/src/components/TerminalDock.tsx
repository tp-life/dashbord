import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { Minus, RefreshCw, ShieldAlert, Terminal, X } from 'lucide-react'
import { wsUrl } from '../api'
import type { Host } from '../types'
import { modKey, useShellChrome } from '@workbench/shell'
import { useEscape } from '@workbench/ui'
import { fitTerminal } from '../ui/fitTerminal'

export interface TermSession {
  key: string
  host: Host
  /** Directory to cd into once connected (e.g. a deployment's remote_dir). */
  cwd?: string
  /** Shown next to the host name, e.g. the deployment it was opened from. */
  label?: string
  /** Optional command queued to be typed into the interactive PTY once connected. */
  pendingCommand?: { text: string; seq: number }
}

type ConnState = 'connecting' | 'connected' | 'disconnected'

const LIGHT_THEME = {
  background: '#ffffff',
  foreground: '#0f172a',
  cursor: '#3b6cf6',
  cursorAccent: '#ffffff',
  selectionBackground: '#3b6cf628',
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

/**
 * Toolbar shortcuts typed into the interactive shell, per OS. They run in the account's login shell
 * (bash, zsh or fish), so they stick to syntax all three accept.
 */
function quickCommands(host: Host): { label: string; cmd: string }[] {
  if (host.os_family === 'darwin') {
    return [
      { label: '端口占用', cmd: 'sudo lsof -nP -iTCP -sTCP:LISTEN' },
      { label: '容器/异常服务', cmd: `docker ps -a 2>/dev/null; launchctl list | awk 'NR==1 || ($2 != "0" && $2 != "-")'` },
      { label: '磁盘/内存', cmd: 'df -h / /System/Volumes/Data; memory_pressure | tail -n 1; vm_stat | head -n 6' },
    ]
  }
  return [
    { label: '端口占用', cmd: 'ss -tlnp' },
    { label: '容器/异常服务', cmd: 'docker ps -a 2>/dev/null || systemctl --failed' },
    { label: '磁盘/内存', cmd: 'df -h && free -h' },
  ]
}

const shQuote = (s: string) => `'${s.replace(/'/g, `'\\''`)}'`

/**
 * SSH terminals that live in the app shell, so switching modules or tabs never drops a session.
 * One session is shown at a time; the others are minimized to chips in the bottom-right corner and
 * stay connected in the background.
 */
export default function TerminalDock({
  sessions,
  activeKey,
  onActivate,
  onMinimize,
  onClose,
  inlineChips = false,
}: {
  sessions: TermSession[]
  activeKey: string | null
  onActivate: (key: string) => void
  onMinimize: () => void
  onClose: (key: string) => void
  /** When true, minimized chips render in-flow inside the shared bottom-right CornerDock container. */
  inlineChips?: boolean
}) {
  const [states, setStates] = useState<Record<string, ConnState>>({})
  const minimized = sessions.filter((s) => s.key !== activeKey)

  return (
    <>
      {sessions.map((s) => (
        <TerminalWindow
          key={s.key}
          session={s}
          visible={s.key === activeKey}
          onState={(st) => setStates((m) => (m[s.key] === st ? m : { ...m, [s.key]: st }))}
          onMinimize={onMinimize}
          onClose={() => onClose(s.key)}
        />
      ))}
      {minimized.length > 0 && (
        <div
          className={
            inlineChips
              ? 'pointer-events-auto flex max-w-[calc(100vw-2rem)] flex-wrap justify-end gap-2'
              : 'fixed bottom-[calc(var(--mobile-nav-h,0px)+var(--ticker-h,0px)+1rem)] right-4 z-[70] flex max-w-[calc(100vw-2rem)] flex-wrap justify-end gap-2'
          }
        >
          {minimized.map((s) => {
            const st = states[s.key] || 'connecting'
            return (
              <div key={s.key} className="flex items-center overflow-hidden rounded-lg border border-hairline bg-canvas text-xs shadow-lg">
                <button type="button" onClick={() => onActivate(s.key)} title="唤醒终端" className="flex items-center gap-2 py-2 pl-3 pr-2 hover:bg-surface-strong">
                  <span className={`h-2 w-2 shrink-0 rounded-full ${st === 'connected' ? 'bg-tone-ok' : st === 'connecting' ? 'bg-tone-warn' : 'bg-tone-error'}`} />
                  <Terminal className="h-3.5 w-3.5 text-muted" />
                  <span className="max-w-[160px] truncate font-medium text-ink">{s.host.name}</span>
                  {s.label && <span className="max-w-[120px] truncate text-muted">{s.label}</span>}
                </button>
                <button type="button" onClick={() => onClose(s.key)} aria-label="关闭终端" title="断开并关闭" className="self-stretch px-2 text-muted hover:bg-surface-strong hover:text-tone-error">
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            )
          })}
        </div>
      )}
    </>
  )
}

function TerminalWindow({
  session,
  visible,
  onState,
  onMinimize,
  onClose,
}: {
  session: TermSession
  visible: boolean
  onState: (s: ConnState) => void
  onMinimize: () => void
  onClose: () => void
}) {
  const { resolvedTheme } = useShellChrome()
  const { host, cwd } = session
  const containerRef = useRef<HTMLDivElement | null>(null)
  const wsRef = useRef<WebSocket | null>(null)
  const termRef = useRef<XTerm | null>(null)
  const fitRef = useRef<(() => void) | null>(null)
  const [status, setStatus] = useState<ConnState>('connecting')
  const [reconnectSeq, setReconnectSeq] = useState(0)
  const lastCmdSeqRef = useRef<number>(0)
  const onStateRef = useRef(onState)
  onStateRef.current = onState

  const termTheme = resolvedTheme === 'dark' ? DARK_THEME : LIGHT_THEME

  useEffect(() => onStateRef.current(status), [status])

  useEffect(() => {
    if (termRef.current) termRef.current.options.theme = termTheme
  }, [termTheme])

  useEffect(() => {
    if (!containerRef.current) return
    setStatus('connecting')

    const term = new XTerm({
      cursorBlink: true,
      fontSize: 13,
      lineHeight: 1.2,
      fontFamily: '"JetBrains Mono", "SF Mono", Menlo, monospace',
      theme: termTheme,
    })
    const fitAddon = new FitAddon()
    term.loadAddon(fitAddon)
    term.open(containerRef.current)
    termRef.current = term

    // Fit synchronously before opening WebSocket so the initial PTY size matches the viewport.
    fitTerminal(term, fitAddon, containerRef.current)

    const ws = new WebSocket(wsUrl(`/api/hosts/${host.id}/ws/ssh?cols=${term.cols}&rows=${term.rows}`))
    wsRef.current = ws

    let rafId = 0
    const syncSize = () => {
      // Hidden (minimized) windows have no size; fit again when shown.
      const el = containerRef.current
      if (!el || el.clientWidth === 0 || el.clientHeight === 0) return
      try {
        const res = fitTerminal(term, fitAddon, el)
        if (res && ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: 'resize', cols: res.cols, rows: res.rows }))
        }
      } catch {
        // ignore
      }
    }
    const scheduleFit = () => {
      cancelAnimationFrame(rafId)
      rafId = requestAnimationFrame(syncSize)
    }
    let disposed = false
    const safeFit = () => {
      if (!disposed) scheduleFit()
    }
    fitRef.current = safeFit
    safeFit()
    // Re-fit after dialog entrance animation and webfont loading settle so bottom rows never clip.
    const settleTimer = window.setTimeout(safeFit, 360)
    document.fonts?.ready?.then(safeFit).catch(() => {})

    ws.onopen = () => {
      if (disposed) return
      setStatus('connected')
      syncSize()
      if (cwd) ws.send(JSON.stringify({ type: 'input', data: `cd ${shQuote(cwd)}\n` }))
    }
    ws.onmessage = (ev) => {
      if (disposed) return
      try {
        const msg = JSON.parse(ev.data)
        if (msg.type === 'data') term.write(msg.data)
      } catch {
        term.write(ev.data)
      }
    }
    ws.onclose = () => {
      if (disposed) return
      setStatus('disconnected')
      term.writeln('\r\n\x1b[33m[连接已断开，点击右上角「重新连接」即可恢复会话]\x1b[0m')
    }

    const disp = term.onData((data) => {
      if (ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'input', data }))
    })

    const ro = new ResizeObserver(safeFit)
    ro.observe(containerRef.current)
    window.addEventListener('resize', safeFit)

    return () => {
      disposed = true
      ws.onopen = null
      ws.onmessage = null
      ws.onclose = null
      cancelAnimationFrame(rafId)
      window.clearTimeout(settleTimer)
      ro.disconnect()
      window.removeEventListener('resize', safeFit)
      disp.dispose()
      ws.close()
      term.dispose()
      termRef.current = null
      fitRef.current = null
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [host.id, cwd, reconnectSeq])

  useEffect(() => {
    if (!visible) return
    const id = requestAnimationFrame(() => {
      fitRef.current?.()
      termRef.current?.focus()
    })
    const settle = window.setTimeout(() => fitRef.current?.(), 340)
    return () => {
      cancelAnimationFrame(id)
      window.clearTimeout(settle)
    }
  }, [visible])

  useEffect(() => {
    if (!visible) return
    const onKey = (e: KeyboardEvent) => {
      // Esc belongs to the shell running in the terminal; minimizing is a button.
      if (e.key.toLowerCase() === 'm' && (e.metaKey || e.ctrlKey) && e.shiftKey) {
        e.preventDefault()
        onMinimize()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [visible, onMinimize])

  // Consume bubbled Esc while terminal is visible so underlying drawers (e.g. HostWorkbenchDrawer) don't close
  // while xterm still receives Esc at the target phase for shell/vim usage.
  useEscape(visible, () => {})

  useEffect(() => {
    const pc = session.pendingCommand
    if (!pc || status !== 'connected' || pc.seq === lastCmdSeqRef.current) return
    const payload = pc.text.endsWith('\n') ? pc.text : pc.text + '\n'
    const timer = window.setTimeout(() => {
      if (wsRef.current?.readyState === WebSocket.OPEN && pc.seq !== lastCmdSeqRef.current) {
        lastCmdSeqRef.current = pc.seq
        wsRef.current.send(JSON.stringify({ type: 'input', data: payload }))
      }
    }, 140)
    return () => window.clearTimeout(timer)
  }, [session.pendingCommand, status])

  const send = (msg: object) => {
    if (wsRef.current?.readyState === WebSocket.OPEN) wsRef.current.send(JSON.stringify(msg))
  }
  const sendInput = (data: string) => send({ type: 'input', data })

  return createPortal(
    <div className={visible ? 'ui-overlay fixed inset-0 z-50 flex items-center justify-center p-2 sm:p-4' : 'hidden'} onMouseDown={(e) => e.target === e.currentTarget && onMinimize()}>
      <div
        onAnimationEnd={() => fitRef.current?.()}
        className="flex h-[90dvh] max-h-[calc(100dvh-1rem)] w-full max-w-5xl flex-col overflow-hidden rounded-2xl border border-hairline bg-canvas shadow-2xl sm:h-[85dvh] sm:max-h-[calc(100dvh-2rem)]"
      >
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-surface/70 px-4 py-2.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <Terminal className="h-4 w-4 shrink-0 text-tone-ok" />
            <span className="truncate font-medium text-ink">{host.name}</span>
            {session.label && <span className="truncate text-xs text-muted">{session.label}</span>}
            <span className="hidden font-mono text-xs text-muted sm:inline">
              {host.username}@{host.host}:{host.port}
              {host.jump_host_name ? ` (跳板: ${host.jump_host_name})` : ''}
            </span>
            <span
              className={`shrink-0 rounded-full px-2 py-0.5 text-[12px] font-medium ${
                status === 'connected' ? 'bg-tone-ok-soft text-tone-ok' : status === 'connecting' ? 'bg-tone-warn-soft text-tone-warn' : 'bg-tone-error-soft text-tone-error'
              }`}
            >
              {status === 'connected' ? '已连接' : status === 'connecting' ? '连接中...' : '已断开'}
            </span>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            {status === 'disconnected' && (
              <button onClick={() => setReconnectSeq((s) => s + 1)} className="ui-btn ui-btn-primary">
                <RefreshCw className="h-3 w-3" /> 重新连接
              </button>
            )}
            {host.username !== 'root' && (
              <button
                disabled={status !== 'connected'}
                onClick={() => send({ type: 'elevate_root' })}
                className="ui-btn h-7 px-2.5 text-[12px] disabled:opacity-40"
                title="无回显注入已加密保存的 sudo 密码并切换为 root 交互终端"
              >
                <ShieldAlert className="h-3.5 w-3.5" />
                sudo -i 切 Root
              </button>
            )}
            {quickCommands(host).map((q) => (
              <button key={q.label} disabled={status !== 'connected'} onClick={() => sendInput(q.cmd + '\n')} title={q.cmd} className="ui-btn h-7 px-2.5 text-[12px] disabled:opacity-40">
                {q.label}
              </button>
            ))}
            <button onClick={onMinimize} title={`最小化到右下角，保持连接（${modKey}+Shift+M）`} aria-label="最小化" className="ui-icon-btn h-7 w-7">
              <Minus className="h-4 w-4" />
            </button>
            <button onClick={onClose} title="断开并关闭" aria-label="关闭" className="ui-icon-btn h-7 w-7 hover:!text-tone-error">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>
        {/* Out-of-flow inset box so FitAddon & DOM verification measure exact available height. */}
        <div className="relative min-h-0 flex-1 overflow-hidden" style={{ backgroundColor: termTheme.background }}>
          <div ref={containerRef} className="absolute inset-x-3 bottom-3.5 top-2.5 overflow-hidden" />
        </div>
      </div>
    </div>,
    document.body,
  )
}
