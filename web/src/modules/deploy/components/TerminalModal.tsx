import { useEffect, useRef, useState } from 'react'
import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { RefreshCw, ShieldAlert, Terminal, X } from 'lucide-react'
import { wsUrl } from '../../../api'
import type { Host } from '../../../types'

interface Props {
  host: Host | null
  onClose: () => void
}

export function TerminalModal({ host, onClose }: Props) {
  const containerRef = useRef<HTMLDivElement | null>(null)
  const wsRef = useRef<WebSocket | null>(null)
  const [status, setStatus] = useState<'connecting' | 'connected' | 'disconnected'>('connecting')
  const [reconnectSeq, setReconnectSeq] = useState(0)

  useEffect(() => {
    if (!host || !containerRef.current) return
    setStatus('connecting')

    const term = new XTerm({
      cursorBlink: true,
      fontSize: 13,
      fontFamily: '"SF Mono", "JetBrains Mono", Menlo, monospace',
      theme: {
        background: '#ffffff',
        foreground: '#1f2937',
        cursor: '#111111',
        cursorAccent: '#ffffff',
        selectionBackground: '#11111122',
        black: '#111111',
        red: '#dc2626',
        green: '#059669',
        yellow: '#b45309',
        blue: '#2563eb',
        magenta: '#7c3aed',
        cyan: '#0e7490',
        white: '#6b7280',
        brightBlack: '#6b7280',
        brightRed: '#ef4444',
        brightGreen: '#10b981',
        brightYellow: '#d97706',
        brightBlue: '#3b82f6',
        brightMagenta: '#8b5cf6',
        brightCyan: '#0891b2',
        brightWhite: '#374151',
      },
    })
    const fitAddon = new FitAddon()
    term.loadAddon(fitAddon)
    term.open(containerRef.current)
    fitAddon.fit()
    term.focus()

    const ws = new WebSocket(wsUrl(`/api/hosts/${host.id}/ws/ssh`))
    wsRef.current = ws

    const syncSize = () => {
      try {
        fitAddon.fit()
        if (ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }))
        }
      } catch {
        // ignore
      }
    }

    ws.onopen = () => {
      setStatus('connected')
      syncSize()
    }
    ws.onmessage = (ev) => {
      try {
        const msg = JSON.parse(ev.data)
        if (msg.type === 'data') {
          term.write(msg.data)
        }
      } catch {
        term.write(ev.data)
      }
    }
    ws.onclose = () => {
      setStatus('disconnected')
      term.writeln('\r\n\x1b[33m[连接已断开，点击右上角「重新连接」即可恢复会话]\x1b[0m')
    }

    const disp = term.onData((data) => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'input', data }))
      }
    })

    const ro = new ResizeObserver(() => syncSize())
    ro.observe(containerRef.current)
    window.addEventListener('resize', syncSize)

    return () => {
      ro.disconnect()
      window.removeEventListener('resize', syncSize)
      disp.dispose()
      ws.close()
      term.dispose()
    }
  }, [host, reconnectSeq])

  if (!host) return null

  const sendInput = (cmd: string) => {
    if (wsRef.current?.readyState === WebSocket.OPEN) {
      wsRef.current.send(JSON.stringify({ type: 'input', data: cmd }))
    }
  }

  const elevateRoot = () => {
    if (wsRef.current?.readyState === WebSocket.OPEN) {
      wsRef.current.send(JSON.stringify({ type: 'elevate_root' }))
    }
  }

  return (
    <div className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="flex h-[85vh] w-full max-w-5xl flex-col overflow-hidden rounded-xl border border-slate-700/80 bg-slate-950 shadow-2xl">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 bg-slate-900/90 px-4 py-2.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <Terminal className="h-4 w-4 shrink-0 text-emerald-400" />
            <span className="truncate font-medium text-slate-100">{host.name}</span>
            <span className="hidden font-mono text-xs text-slate-400 sm:inline">
              {host.username}@{host.host}:{host.port}
              {host.jump_host_name ? ` (跳板: ${host.jump_host_name})` : ''}
            </span>
            <span
              className={`shrink-0 rounded-full px-2 py-0.5 text-[12px] font-medium ${
                status === 'connected'
                  ? 'bg-emerald-500/15 text-emerald-300'
                  : status === 'connecting'
                  ? 'bg-amber-500/15 text-amber-300'
                  : 'bg-rose-500/15 text-rose-300'
              }`}
            >
              {status === 'connected' ? '已连接' : status === 'connecting' ? '连接中...' : '已断开'}
            </span>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            {status === 'disconnected' && (
              <button
                onClick={() => setReconnectSeq((s) => s + 1)}
                className="inline-flex h-7 items-center gap-1 rounded-lg bg-indigo-600 px-2.5 text-xs font-medium text-white hover:bg-indigo-500"
              >
                <RefreshCw className="h-3 w-3" /> 重新连接
              </button>
            )}
            {host.username !== 'root' && (
              <button
                disabled={status !== 'connected'}
                onClick={elevateRoot}
                className="inline-flex h-7 items-center gap-1 rounded-lg border px-2.5 text-xs font-medium transition disabled:opacity-40 border-hairline bg-canvas text-body shadow-xs hover:border-hairline-strong hover:bg-surface hover:text-ink"
                title="无回显注入已加密保存的 sudo 密码并切换为 root 交互终端"
              >
                <ShieldAlert className="h-3.5 w-3.5" />
                sudo -i 切 Root
              </button>
            )}
            <button
              disabled={status !== 'connected'}
              onClick={() => sendInput('ss -tlnp\n')}
              className="inline-flex h-7 items-center rounded-lg border border-slate-700 bg-slate-800 px-2 text-[12px] text-slate-300 hover:bg-slate-700 disabled:opacity-40"
            >
              端口占用
            </button>
            <button
              disabled={status !== 'connected'}
              onClick={() => sendInput('docker ps -a 2>/dev/null || systemctl --failed\n')}
              className="inline-flex h-7 items-center rounded-lg border border-slate-700 bg-slate-800 px-2 text-[12px] text-slate-300 hover:bg-slate-700 disabled:opacity-40"
            >
              容器/异常服务
            </button>
            <button
              disabled={status !== 'connected'}
              onClick={() => sendInput('df -h && free -h\n')}
              className="inline-flex h-7 items-center rounded-lg border border-slate-700 bg-slate-800 px-2 text-[12px] text-slate-300 hover:bg-slate-700 disabled:opacity-40"
            >
              磁盘/内存
            </button>
            <button onClick={onClose} className="rounded-lg p-1.5 text-slate-400 hover:bg-slate-800 hover:text-slate-100">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>
        <div ref={containerRef} className="min-h-0 flex-1 overflow-hidden p-2" />
      </div>
    </div>
  )
}
export default TerminalModal
