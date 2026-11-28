import { useEffect, useRef, useState } from 'react'
import { Terminal as XTerm } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { ShieldAlert, Terminal, X } from 'lucide-react'
import { wsUrl } from '../api'
import type { Host } from '../types'

interface Props {
  host: Host | null
  onClose: () => void
}

export function TerminalModal({ host, onClose }: Props) {
  const containerRef = useRef<HTMLDivElement | null>(null)
  const wsRef = useRef<WebSocket | null>(null)
  const [connected, setConnected] = useState(false)

  useEffect(() => {
    if (!host || !containerRef.current) return

    const term = new XTerm({
      cursorBlink: true,
      fontSize: 13,
      fontFamily: '"SF Mono", "JetBrains Mono", Menlo, monospace',
      theme: {
        background: '#090d16',
        foreground: '#e2e8f0',
        cursor: '#818cf8',
        selectionBackground: '#4f46e544',
      },
    })
    const fitAddon = new FitAddon()
    term.loadAddon(fitAddon)
    term.open(containerRef.current)
    fitAddon.fit()

    const ws = new WebSocket(wsUrl(`/api/hosts/${host.id}/ws/ssh`))
    wsRef.current = ws

    ws.onopen = () => {
      setConnected(true)
      ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }))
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
      setConnected(false)
      term.writeln('\r\n\x1b[33m[连接已断开]\x1b[0m')
    }

    const disp = term.onData((data) => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'input', data }))
      }
    })

    const onResize = () => {
      fitAddon.fit()
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }))
      }
    }
    window.addEventListener('resize', onResize)

    return () => {
      window.removeEventListener('resize', onResize)
      disp.dispose()
      ws.close()
      term.dispose()
    }
  }, [host])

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
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-sm">
      <div className="flex h-[84vh] w-full max-w-5xl flex-col overflow-hidden rounded-xl border border-slate-700/80 bg-[#090d16] shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-800 bg-slate-900/90 px-4 py-2.5">
          <div className="flex items-center gap-3">
            <Terminal className="h-4 w-4 text-emerald-400" />
            <span className="font-medium text-slate-100">{host.name}</span>
            <span className="font-mono text-xs text-slate-400">
              {host.username}@{host.host}:{host.port}
            </span>
            <span
              className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${
                connected ? 'bg-emerald-500/15 text-emerald-300' : 'bg-slate-700 text-slate-400'
              }`}
            >
              {connected ? '已连接' : '连接中...'}
            </span>
          </div>

          <div className="flex items-center gap-2">
            {host.username !== 'root' && (
              <button
                onClick={elevateRoot}
                className="flex items-center gap-1.5 rounded-lg border border-amber-500/40 bg-amber-500/15 px-3 py-1 text-xs font-medium text-amber-300 transition hover:bg-amber-500/25"
                title="自动注入已加密保存的 sudo 密码并切换为 root 交互终端"
              >
                <ShieldAlert className="h-3.5 w-3.5" />
                一键 sudo -i 切 Root
              </button>
            )}
            <button
              onClick={() => sendInput('df -h && free -h\n')}
              className="rounded-lg border border-slate-700 bg-slate-800 px-2.5 py-1 text-xs text-slate-300 hover:bg-slate-700"
            >
              磁盘/内存
            </button>
            <button
              onClick={() => sendInput('systemctl --failed\n')}
              className="rounded-lg border border-slate-700 bg-slate-800 px-2.5 py-1 text-xs text-slate-300 hover:bg-slate-700"
            >
              异常服务
            </button>
            <button onClick={onClose} className="rounded-lg p-1.5 text-slate-400 hover:bg-slate-800 hover:text-slate-100">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>
        <div ref={containerRef} className="flex-1 overflow-hidden p-2" />
      </div>
    </div>
  )
}
