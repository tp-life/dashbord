import { useCallback, useContext, useEffect, useRef, useState } from 'react'
import { ArrowUpRight, Cable, Loader2, RefreshCw, X } from 'lucide-react'
import { api } from './runtime'
import { useEscape } from './runtime'
import { openDeployHost, openLink, useLiveEvent } from './runtime'
import { isLocalHost } from './runtime'
import { FrpMachinesV1, type MachineChoice } from './networkMachines'
import { EmptyState, Pill, Tag, type Tone } from './runtime'
import { startPolling } from './runtime'
import { ModalShell } from './runtime'

export interface FrpServer {
  id: string
  host_id: string
  host_name: string
  addr: string
  bind_port: number
  subdomain_host: string
  vhost_http_port: number
  allow_ports: string
  dashboard_port: number
  dashboard_addr: string
  version: string
  managed: boolean
  external: boolean
  has_token?: boolean
  secret_unreadable?: boolean
  config_path: string
  service: string
  client_count: number
}

export interface FrpClient {
  id: string
  server_id: string
  host_id: string
  host_name: string
  name: string
  admin_port: number
  version: string
  bin_path: string
  extra: string
  instance_key?: string
  local: boolean
  server_name: string
  server_addr: string
}

export interface FrpProxy {
  /** 仅列表读取时提供，旧服务缺少版本时禁用条件写入。 */
  revision?: string
  id: string
  client_id: string
  name: string
  type: 'tcp' | 'udp' | 'http' | 'https' | 'tcpmux' | 'stcp' | 'xtcp' | 'sudp' | 'visitor'
  local_ip: string
  local_port: number
  remote_port: number
  subdomain: string
  enabled: boolean
  options_json?: string
  fallback_to?: string
  has_http_pass?: boolean
  /** visitor: the stcp / xtcp / sudp tunnel it opens, and the local port it listens on. */
  target_id?: string
  bind_port?: number
}

export const isP2P = (t: string) => t === 'stcp' || t === 'xtcp' || t === 'sudp'

export interface Overview {
  servers: FrpServer[]
  clients: FrpClient[]
  proxies: FrpProxy[]
  local_unsupported: string
}

export interface ServerLive {
  info?: {
    version: string
    totalTrafficIn: number
    totalTrafficOut: number
    curConns: number
    clientCounts: number
    vhostHTTPPort?: number
    vhostHTTPSPort?: number
    subdomainHost?: string
  }
  proxies?: { name: string; type: string; status: string; todayTrafficIn: number; todayTrafficOut: number; curConns: number; access?: string[] }[]
  error?: string
}

interface ClientLive {
  state: 'running' | 'stopped' | 'failed' | 'not_installed' | 'unknown'
  proxies?: { name: string; type: string; status: string; err: string; remote_addr: string }[]
  /** Whether each tunnel's local service answers, checked from the client's machine (by tunnel id). */
  probes?: Record<string, ProbeResult>
  error?: string
}

export interface ProbeResult {
  ok: boolean
  unknown?: boolean
  error?: string
  hint?: string
}

export const CLIENT_STATE: Record<ClientLive['state'], { label: string; tone: Tone }> = {
  running: { label: '运行中', tone: 'ok' },
  stopped: { label: '已停止', tone: 'neutral' },
  failed: { label: '失败', tone: 'error' },
  not_installed: { label: '未安装', tone: 'warn' },
  unknown: { label: '未知', tone: 'neutral' },
}

export const clientLabel = (c: FrpClient) => (c.local ? '本机' : c.host_name || c.name)

/** How a server is shown: the host it runs on, or its address for an external one. */
export const serverLabel = (s: FrpServer) => (s.external ? `外部 ${s.addr}` : s.host_name || '（机器已删除）')

/** A managed machine's name that jumps to it in 部署 · 机器 (or 项目 · 本机 for __local__). */
export function HostLink({ hostId, name, className, onNavigate }: { hostId?: string; name?: string; className?: string; onNavigate?: () => void }) {
  if (!hostId || !name) return <span className={className}>{name || '（机器已删除）'}</span>
  if (isLocalHost(hostId)) {
    return (
      <button
        type="button"
        title="在 项目 · 本机 中查看"
        onClick={(e) => {
          e.stopPropagation()
          onNavigate?.()
          openLink({ module: 'local' })
        }}
        className={`text-left hover:text-tone-info hover:underline ${className || ''}`}
      >
        {name}
      </button>
    )
  }
  return (
    <button
      type="button"
      title="在 项目 · 机器 中查看"
      onClick={(e) => {
        e.stopPropagation()
        onNavigate?.()
        openDeployHost({ kind: 'show', query: name, hostId })
      }}
      className={`text-left hover:text-tone-info hover:underline ${className || ''}`}
    >
      {name}
    </button>
  )
}

/** A client's machine: 本机, or a link to its host. */
export function ClientName({ c, className }: { c: FrpClient; className?: string }) {
  if (c.local) return <span className={className}>本机</span>
  return c.host_name ? <HostLink hostId={c.host_id} name={c.host_name} className={className} /> : <span className={className}>{c.name}</span>
}

/** A server's machine: a link to its host, or its address for an external server. */
export function ServerName({ s, className, onNavigate }: { s: FrpServer; className?: string; onNavigate?: () => void }) {
  if (s.external) return <span className={className}>外部服务端</span>
  return <HostLink hostId={s.host_id} name={s.host_name} className={className} onNavigate={onNavigate} />
}

/** 接收 active（boolean，组网页前台状态），返回模块概览和运行状态控制器。概览失败时撤下可写列表。 */
export function useFrp(active: boolean) {
  const [ov, setOv] = useState<Overview | null>(null)
  const [err, setErr] = useState('')
  const [refreshing, setRefreshing] = useState(false)
  const [serverLive, setServerLive] = useState<Record<string, ServerLive>>({})
  const [clientLive, setClientLive] = useState<Record<string, ClientLive>>({})

  const request = useRef<AbortController | null>(null)
  const visible = useRef(active)
  const probes = useRef(new Set<AbortController>())

  /** 无参数，返回 Promise<Overview | null>。写后刷新可能与实时通知交错，只交付最新一轮，取消时静默退出。 */
  const refresh = useCallback(async (): Promise<Overview | null> => {
    if (!visible.current) return null
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    try {
      const next = await api<Overview>('/api/frp/overview', { signal: controller.signal })
      if (controller.signal.aborted) return null
      setOv(next)
      setErr('')
      return next
    } catch (error) {
      if (controller.signal.aborted) return null
      setOv(null)
      setErr(error instanceof Error ? error.message : '无法读取 FRP 配置')
      return null
    }
  }, [])

  /** 接收 o（可空概览）和 what（探测范围），返回 Promise<void>。单机不可达时记录该机器的错误，其余探测继续。 */
  const refreshLive = useCallback(async (o: Overview | null, what: 'servers' | 'clients' | 'all') => {
    if (!o || !visible.current) return
    const controller = new AbortController()
    const { signal } = controller
    probes.current.add(controller)
    setRefreshing(true)
    // 服务端和客户端各自按需探测，离开组网页时同时取消，避免旧结果写入重新打开的页面。
    const tasks: Promise<void>[] = []
    if (what !== 'clients') {
      for (const { id } of o.servers) {
        tasks.push(api<ServerLive>(`/api/frp/servers/${encodeURIComponent(id)}/live`, { signal }).then((live) => {
          if (!signal.aborted) setServerLive((old) => ({ ...old, [id]: live }))
        }).catch((error) => {
          if (!signal.aborted) setServerLive((old) => ({ ...old, [id]: { error: error.message } }))
        }))
      }
    }
    if (what !== 'servers') {
      for (const { id } of o.clients) {
        tasks.push(api<ClientLive>(`/api/frp/clients/${encodeURIComponent(id)}/live`, { signal }).then((live) => {
          if (!signal.aborted) setClientLive((old) => ({ ...old, [id]: live }))
        }).catch((error) => {
          if (!signal.aborted) setClientLive((old) => ({ ...old, [id]: { state: 'unknown', error: error.message } }))
        }))
      }
    }
    await Promise.allSettled(tasks)
    probes.current.delete(controller)
    if (!signal.aborted && !probes.current.size) setRefreshing(false)
  }, [])

  useEffect(() => {
    visible.current = active
    const pending = probes.current
    setRefreshing(false)
    if (active) void refresh()
    else {
      setOv(null)
      setServerLive({})
      setClientLive({})
    }
    return () => {
      visible.current = false
      request.current?.abort()
      for (const task of pending) task.abort()
      pending.clear()
    }
  }, [active, refresh])

  useLiveEvent(
    useCallback(
      (msg) => {
        if (!active || (msg.type !== 'frp.changed' && msg.type !== 'reset')) return
        refresh().then((next) => {
          if (next) refreshLive(next, 'all')
        })
      },
      [active, refresh, refreshLive],
    ),
  )

  return { ov, err, refreshing, refresh, serverLive, clientLive, refreshLive }
}

export type FrpData = ReturnType<typeof useFrp>

export function useLivePolling(data: FrpData, active: boolean, what: 'servers' | 'clients' | 'all') {
  const { ov, refreshLive } = data
  const key = ov ? `${ov.servers.map((s) => s.id).join()}|${ov.clients.map((c) => c.id).join()}` : ''
  useEffect(() => {
    if (!active || !ov) return
    return startPolling(() => refreshLive(ov, what), 20000)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, key, what])
}

// ---------- shared bits ----------

export function Modal({ title, onClose, children, wide }: { title: React.ReactNode; onClose: () => void; children: React.ReactNode; wide?: boolean }) {
  useEscape(true, onClose)
  return (
    <ModalShell>
      <div className={`flex max-h-[92dvh] w-full ${wide ? 'max-w-3xl' : 'max-w-lg'} flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl`}>
        <div className="flex items-center justify-between border-b border-hairline-soft px-5 py-3.5">
          <span className="font-semibold text-ink">{title}</span>
          <button onClick={onClose} className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink" aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto p-5 text-xs">{children}</div>
      </div>
    </ModalShell>
  )
}

/**
 * 接收 mode（安装类型）、exclude（Set<string>，已安装机器）及 onClose（关闭回调），返回选择弹窗。
 * 机器目录缺席时保留错误说明。frps 只提供 Linux 目标，frpc 允许 macOS。
 */
export function HostPicker({ mode, exclude, onClose }: { mode: 'frps' | 'frpc'; exclude: Set<string>; onClose: () => void }) {
  const machines = useContext(FrpMachinesV1)
  const [hosts, setHosts] = useState<MachineChoice[] | null>(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    setHosts(null)
    setErr('')
    if (!machines) {
      setErr('机器目录不可用，请确认部署功能及访问权限')
      return
    }
    let closed = false
    void machines.list().then((rows) => {
      if (!closed) setHosts(mode === 'frpc' ? rows : rows.filter((h) => h.os_family !== 'darwin'))
    }).catch(() => {
      if (!closed) setErr('无法读取机器目录')
    })
    return () => { closed = true }
  }, [mode, machines])
  /** 接收 h（MachineChoice，候选机器），无返回值。由机器所有者重新解析标识并确认安装。 */
  const pick = (h: MachineChoice) => {
    onClose()
    openDeployHost({ kind: 'frp', mode, hostId: h.id, from: { module: 'network', tab: mode === 'frps' ? 'frp-servers' : 'frp-clients' } })
  }
  return (
    <Modal title={mode === 'frps' ? '选择安装 frps 的机器' : '选择安装 frpc 的机器'} onClose={onClose}>
      <p className="mb-3 text-muted">
        {mode === 'frps' ? '服务端需要公网 IP（或可从公网访问的端口）。' : '机器能通过 SSH 连上即可，无需公网 IP（例如家里 NAS、内网服务器）。'}
        列表来自「部署 · 机器」，{mode === 'frps' ? '仅支持 Linux。' : '支持 Linux（systemd）与 macOS（launchd）。'}
      </p>
      {err && <div className="text-tone-error">{err}</div>}
      {!hosts && !err && <Loader2 className="h-4 w-4 animate-spin text-muted" />}
      {hosts && hosts.length === 0 && (
        <div className="text-muted">
          还没有可用机器，
          <button className="text-tone-info hover:underline" onClick={() => { onClose(); openDeployHost({ kind: 'create', input: {} }) }}>
            去添加一台
          </button>
          。
        </div>
      )}
      <div className="space-y-1.5">
        {machines && hosts?.map((h) => (
          <div key={h.id} className="flex items-center gap-1">
            <button
              onClick={() => pick(h)}
              className="flex min-w-0 flex-1 items-center justify-between rounded-lg border border-hairline-soft px-3 py-2 text-left hover:bg-surface"
            >
              <span>
                <span className="font-medium text-ink">{h.name}</span>
                <span className="ml-2 font-mono text-muted">{h.host}</span>
              </span>
              <span className="flex items-center gap-1.5">
                {exclude.has(h.id) && <Tag>已安装，可重装</Tag>}
                <Pill tone={h.status === 'online' ? 'ok' : h.status === 'offline' ? 'error' : 'neutral'} dot>
                  {h.status === 'online' ? '在线' : h.status === 'offline' ? '离线' : '未知'}
                </Pill>
              </span>
            </button>
            <button
              type="button"
              className="ui-icon-btn shrink-0"
              title="在 项目 · 机器 中查看"
              onClick={() => {
                onClose()
                openDeployHost({ kind: 'show', query: h.name, hostId: h.id })
              }}
            >
              <ArrowUpRight className="h-4 w-4" />
            </button>
          </div>
        ))}
      </div>
    </Modal>
  )
}

export function LoadingOrError({ data }: { data: FrpData }) {
  if (data.err)
    return (
      <EmptyState
        icon={Cable}
        title="无法读取 frp 数据"
        description={data.err}
        action={
          <button className="ui-btn" onClick={data.refresh}>
            <RefreshCw className="h-3.5 w-3.5" /> 重试
          </button>
        }
      />
    )
  return (
    <div className="flex items-center justify-center py-16">
      <Loader2 className="h-5 w-5 animate-spin text-muted" />
    </div>
  )
}

// ---------- servers ----------

export type EditorMode = 'tcp' | 'udp' | 'http' | 'p2p' | 'visitor'
