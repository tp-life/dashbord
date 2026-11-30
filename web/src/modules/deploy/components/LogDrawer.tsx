import { useEffect, useRef, useState } from 'react'
import { Copy, Pause, Play, ScrollText, Search, Trash2, X } from 'lucide-react'
import { wsUrl } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import type { Deployment } from '../../../types'

function formatLogSourceHint(d: Deployment): string {
  if (d.legacy_log_path?.trim()) return `tail -n 200 -F ${d.legacy_log_path.trim()}`
  if (d.process_mode === 'docker') {
    const cname = d.docker_config?.container_name?.trim() || d.service_name || `dashbord-${d.project_slug}`
    return d.docker_config?.deploy_mode === 'compose'
      ? `docker compose -p ${cname} logs -f --tail 200`
      : `docker logs -f --tail 200 ${cname}`
  }
  if (d.process_mode === 'static' && d.caddy_enabled) return 'journalctl -u caddy -n 200 -f'
  return `journalctl -u ${d.service_name || 'app'} -n 200 -f`
}

interface Props {
  deployment: Deployment | null
  onClose: () => void
}

export function LogDrawer({ deployment, onClose }: Props) {
  const [lines, setLines] = useState<string[]>([])
  const [filter, setFilter] = useState('')
  const [paused, setPaused] = useState(false)
  const [status, setStatus] = useState<'connecting' | 'streaming' | 'closed'>('connecting')
  const bottomRef = useRef<HTMLDivElement | null>(null)
  const pausedRef = useRef(false)

  useEscape(Boolean(deployment), onClose)

  useEffect(() => {
    pausedRef.current = paused
  }, [paused])

  useEffect(() => {
    if (!deployment) return
    setLines([])
    setStatus('connecting')
    const ws = new WebSocket(wsUrl(`/api/deployments/${deployment.id}/ws/logs`))
    ws.onopen = () => setStatus('streaming')
    ws.onmessage = (ev) => {
      try {
        const msg = JSON.parse(ev.data)
        const text = msg.type === 'error' ? `[ERROR] ${msg.message}` : msg.message
        setLines((prev) => {
          const next = [...prev, text]
          return next.length > 1500 ? next.slice(-1500) : next
        })
      } catch {
        setLines((prev) => [...prev, ev.data])
      }
    }
    ws.onclose = () => setStatus('closed')
    return () => ws.close()
  }, [deployment])

  useEffect(() => {
    if (!pausedRef.current) {
      bottomRef.current?.scrollIntoView({ behavior: 'auto' })
    }
  }, [lines])

  if (!deployment) return null

  const visible = filter.trim()
    ? lines.filter((l) => l.toLowerCase().includes(filter.trim().toLowerCase()))
    : lines

  return (
    <div className="fixed inset-0 z-50 flex justify-end bg-slate-900/60 backdrop-blur-xs">
      <div className="flex h-full w-full max-w-4xl flex-col border-l border-slate-800 bg-slate-950 shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-800 bg-slate-900 px-5 py-3.5">
          <div className="flex items-center gap-3">
            <ScrollText className="h-4 w-4 text-indigo-400" />
            <div>
              <div className="font-medium text-slate-100">
                实时日志 · {deployment.project_name} @ {deployment.host_name}
                {deployment.instance_name ? ` (${deployment.instance_name})` : ''}
              </div>
              <div className="font-mono text-xs text-slate-400">
                {formatLogSourceHint(deployment)}
              </div>
            </div>
          </div>
          <div className="flex items-center gap-2">
            <span
              className={`rounded-full px-2 py-0.5 text-[12px] ${
                status === 'streaming'
                  ? 'bg-emerald-500/15 text-emerald-300'
                  : status === 'connecting'
                  ? 'bg-amber-500/15 text-amber-300'
                  : 'bg-slate-800 text-slate-400'
              }`}
            >
              {status === 'streaming' ? '实时流式追踪中' : status === 'connecting' ? '连接中...' : '已断开'}
            </span>
            <button onClick={onClose} className="rounded-lg p-1.5 text-slate-400 hover:bg-slate-800 hover:text-slate-100">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        <div className="flex items-center gap-2 border-b border-slate-800 bg-slate-900/50 px-4 py-2">
          <div className="relative flex-1">
            <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-slate-500" />
            <input
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder="关键字过滤日志（如 error / panic / 500）..."
              className="w-full rounded-lg border border-slate-700/80 bg-slate-950 py-1.5 pl-8 pr-3 text-xs text-slate-200 focus:border-indigo-500 focus:outline-none"
            />
          </div>
          <button
            onClick={() => setPaused((p) => !p)}
            className="flex items-center gap-1 rounded-lg border border-slate-700 bg-slate-800 px-2.5 py-1.5 text-xs text-slate-200 hover:bg-slate-700"
          >
            {paused ? <Play className="h-3.5 w-3.5" /> : <Pause className="h-3.5 w-3.5" />}
            {paused ? '继续滚动' : '暂停滚动'}
          </button>
          <button
            onClick={() => navigator.clipboard.writeText(visible.join('\n'))}
            className="flex items-center gap-1 rounded-lg border border-slate-700 bg-slate-800 px-2.5 py-1.5 text-xs text-slate-200 hover:bg-slate-700"
          >
            <Copy className="h-3.5 w-3.5" />
            复制
          </button>
          <button
            onClick={() => setLines([])}
            className="flex items-center gap-1 rounded-lg border border-slate-700 bg-slate-800 px-2.5 py-1.5 text-xs text-slate-300 hover:bg-slate-700"
          >
            <Trash2 className="h-3.5 w-3.5" />
            清屏
          </button>
        </div>

        <div className="flex-1 overflow-y-auto ui-code p-4 font-mono text-xs leading-relaxed text-slate-200">
          {visible.length === 0 ? (
            <div className="py-12 text-center text-slate-500">等待日志输出...</div>
          ) : (
            visible.map((line, i) => (
              <div
                key={i}
                className={`whitespace-pre-wrap break-all py-0.5 ${
                  /error|fatal|panic|fail|exception/i.test(line)
                    ? 'text-rose-300'
                    : /warn/i.test(line)
                    ? 'text-amber-300'
                    : 'text-slate-300'
                }`}
              >
                {line}
              </div>
            ))
          )}
          <div ref={bottomRef} />
        </div>
      </div>
    </div>
  )
}
