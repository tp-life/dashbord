import { useEffect, useRef, useState } from 'react'
import { Copy, Pause, Play, ScrollText, Search, Trash2, X } from 'lucide-react'
import { wsUrl } from '../runtime'
import { useEscape } from '../runtime'
import type { Deployment } from '../runtime'
import { useFocusTrap } from '../runtime'
import { copyText } from '../runtime'

function formatLogSourceHint(d: Deployment, mac: boolean): string {
  if (d.legacy_log_path?.trim()) return `tail -n 200 -F ${d.legacy_log_path.trim()}`
  if (d.process_mode === 'process') return `本机服务托管轮转日志 · ${d.service_name || d.project_slug || 'process'}`
  if (d.process_mode === 'docker') {
    const cname = d.docker_config?.container_name?.trim() || d.service_name || `dashbord-${d.project_slug}`
    return d.docker_config?.deploy_mode === 'compose'
      ? `docker compose -p ${cname} logs -f --tail 200`
      : `docker logs -f --tail 200 ${cname}`
  }
  if (d.process_mode === 'static' && d.caddy_enabled) return mac ? 'tail -n 200 -F /var/log/caddy/caddy.log' : 'journalctl -u caddy -n 200 -f'
  return mac
    ? `tail -n 200 -F /var/log/dashbord/${d.service_name || 'app'}.log`
    : `journalctl -u ${d.service_name || 'app'} -n 200 -f`
}

interface Props {
  deployment: Deployment | null
  /** target host runs macOS (logs come from launchd log files instead of journald) */
  mac?: boolean
  onClose: () => void
}

export function LogDrawer({ deployment, mac = false, onClose }: Props) {
  const [lines, setLines] = useState<string[]>([])
  const [filter, setFilter] = useState('')
  const [paused, setPaused] = useState(false)
  const [status, setStatus] = useState<'connecting' | 'streaming' | 'closed'>('connecting')
  const bottomRef = useRef<HTMLDivElement | null>(null)
  const pausedRef = useRef(false)

  useEscape(Boolean(deployment), onClose)
  const layerRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(layerRef, Boolean(deployment), 'container')

  useEffect(() => {
    pausedRef.current = paused
  }, [paused])

  const deploymentId = deployment?.id
  useEffect(() => {
    if (!deploymentId) return
    setLines([])
    setStatus('connecting')
    const ws = new WebSocket(wsUrl(`/api/deployments/${deploymentId}/ws/logs`))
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
    return () => {
      ws.onclose = null
      ws.close()
    }
  }, [deploymentId])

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
    <div ref={layerRef} className="ui-overlay ui-overlay-drawer fixed inset-0 z-50 flex justify-end">
      <div role="dialog" aria-modal="true" aria-label="实时日志" className="flex h-full w-full max-w-4xl flex-col border-l border-hairline-soft bg-surface pb-[env(safe-area-inset-bottom)] pt-[env(safe-area-inset-top)] shadow-2xl sm:pb-0 sm:pt-0">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-canvas px-4 py-3 sm:flex-nowrap sm:px-5 sm:py-3.5">
          <div className="flex min-w-0 flex-1 items-center gap-2.5 sm:gap-3">
            <ScrollText className="h-4 w-4 shrink-0 text-tone-info" />
            <div className="min-w-0">
              <div className="truncate font-medium text-ink">
                实时日志 · {deployment.project_name} @ {deployment.host_name}
                {deployment.instance_name ? ` (${deployment.instance_name})` : ''}
              </div>
              <div className="truncate font-mono text-xs text-muted">
                {formatLogSourceHint(deployment, mac)}
              </div>
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <span
              className={`rounded-full px-2 py-0.5 text-[12px] ${
                status === 'streaming'
                  ? 'bg-tone-ok-soft text-tone-ok'
                  : status === 'connecting'
                  ? 'bg-tone-warn-soft text-tone-warn'
                  : 'bg-surface-strong text-muted'
              }`}
            >
              {status === 'streaming' ? '实时流式追踪中' : status === 'connecting' ? '连接中...' : '已断开'}
            </span>
            <button onClick={onClose} className="rounded-lg p-1.5 text-muted hover:bg-surface-strong hover:text-ink" aria-label="关闭">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2 border-b border-hairline-soft bg-canvas px-3 py-2 sm:flex-nowrap sm:px-4">
          <div className="relative min-w-[160px] flex-1">
            <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-muted" />
            <input
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder="关键字过滤日志（如 error / panic / 500）..."
              className="w-full rounded-lg border border-hairline bg-surface py-1.5 pl-8 pr-3 text-xs text-ink focus:border-hairline-strong focus:outline-none"
            />
          </div>
          <button
            onClick={() => setPaused((p) => !p)}
            className="flex items-center gap-1 rounded-lg border border-hairline bg-surface-strong px-2.5 py-1.5 text-xs text-ink hover:bg-surface-strong"
          >
            {paused ? <Play className="h-3.5 w-3.5" /> : <Pause className="h-3.5 w-3.5" />}
            {paused ? '继续滚动' : '暂停滚动'}
          </button>
          <button
            onClick={() => void copyText(visible.join('\n'))}
            className="flex items-center gap-1 rounded-lg border border-hairline bg-surface-strong px-2.5 py-1.5 text-xs text-ink hover:bg-surface-strong"
          >
            <Copy className="h-3.5 w-3.5" />
            复制
          </button>
          <button
            onClick={() => setLines([])}
            className="flex items-center gap-1 rounded-lg border border-hairline bg-surface-strong px-2.5 py-1.5 text-xs text-body hover:bg-surface-strong"
          >
            <Trash2 className="h-3.5 w-3.5" />
            清屏
          </button>
        </div>

        <div className="flex-1 overflow-y-auto ui-code p-4 font-mono text-xs leading-relaxed text-ink">
          {visible.length === 0 ? (
            <div className="py-12 text-center text-muted">等待日志输出...</div>
          ) : (
            visible.map((line, i) => (
              <div
                key={i}
                className={`whitespace-pre-wrap break-all py-0.5 ${
                  /error|fatal|panic|fail|exception/i.test(line)
                    ? 'text-tone-error'
                    : /warn/i.test(line)
                    ? 'text-tone-warn'
                    : 'text-body'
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
