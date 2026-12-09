import { useCallback, useEffect, useMemo, useState } from 'react'
import { ArrowUpRight, Cable, ExternalLink, FileCode2, FileInput, Gauge, Globe, Settings2, ShieldCheck, Laptop, Loader2, Pencil, Play, Plus, RefreshCw, RotateCw, Server, Square, SquarePen, Trash2, Upload, X } from 'lucide-react'
import { api, formatBytes } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import { useShell } from '../../../shell/context'
import { openDeployHost } from '../../../shell/live'
import type { Host, InitTask } from '../../../types'
import { ServerConfigViewer, ServerSettingsModal } from './ServerSettings'
import { ClientSettingsModal } from './ClientSettings'
import { ClientExtraEditor, LocalImportModal, type LocalDetection } from './LocalImport'
import { ConnectGuide, ServerProxyList } from './ConnectGuide'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, RowMenu, Segmented, StatGrid, StatTile, Tag, type Tone } from '../../../ui/kit'
import { startPolling } from '../../../hooks/usePolling'

// ---------- types ----------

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
  local: boolean
  server_name: string
  server_addr: string
}

export interface FrpProxy {
  id: string
  client_id: string
  name: string
  type: 'tcp' | 'udp' | 'http' | 'stcp' | 'xtcp' | 'visitor'
  local_ip: string
  local_port: number
  remote_port: number
  subdomain: string
  enabled: boolean
  /** visitor: the stcp / xtcp tunnel it opens, and the local port it listens on. */
  target_id?: string
  bind_port?: number
}

export const isP2P = (t: string) => t === 'stcp' || t === 'xtcp'

const TYPE_LABEL: Record<FrpProxy['type'], string> = {
  tcp: 'TCP',
  udp: 'UDP',
  http: 'HTTP',
  stcp: 'P2P · 中转',
  xtcp: 'P2P · 直连',
  visitor: 'P2P 访问端',
}

interface Overview {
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

interface ProbeResult {
  ok: boolean
  unknown?: boolean
  error?: string
  hint?: string
}

const CLIENT_STATE: Record<ClientLive['state'], { label: string; tone: Tone }> = {
  running: { label: '运行中', tone: 'ok' },
  stopped: { label: '已停止', tone: 'neutral' },
  failed: { label: '失败', tone: 'error' },
  not_installed: { label: '未安装', tone: 'warn' },
  unknown: { label: '未知', tone: 'neutral' },
}

const clientLabel = (c: FrpClient) => (c.local ? '本机' : c.host_name || c.name)

const FRP_SERVERS = { module: 'tailscale', tab: 'frp-servers' }
const FRP_CLIENTS = { module: 'tailscale', tab: 'frp-clients' }

/** How a server is shown: the host it runs on, or its address for an external one. */
export const serverLabel = (s: FrpServer) => (s.external ? `外部 ${s.addr}` : s.host_name || '（机器已删除）')

/** A managed machine's name that jumps to it in 部署 · 机器 (plain text when the host is gone). */
export function HostLink({ hostId, name, className, onNavigate }: { hostId?: string; name?: string; className?: string; onNavigate?: () => void }) {
  if (!hostId || !name) return <span className={className}>{name || '（机器已删除）'}</span>
  return (
    <button
      type="button"
      title="在 部署 · 机器 中查看"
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

/** The address visitors use for a tunnel. */
export function publicAddr(p: FrpProxy, srv?: FrpServer): string {
  if (!srv || isP2P(p.type) || p.type === 'visitor') return ''
  if (p.type === 'http') return srv.subdomain_host ? `https://${p.subdomain}.${srv.subdomain_host}` : ''
  return `${srv.addr}:${p.remote_port}`
}

// ---------- data hook ----------

/** Loads the frp overview and, on demand, the live status of servers and clients. */
export function useFrp(active: boolean) {
  const [ov, setOv] = useState<Overview | null>(null)
  const [err, setErr] = useState('')
  const [serverLive, setServerLive] = useState<Record<string, ServerLive>>({})
  const [clientLive, setClientLive] = useState<Record<string, ClientLive>>({})

  const refresh = useCallback(async () => {
    try {
      setOv(await api<Overview>('/api/frp/overview'))
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [])

  const refreshLive = useCallback(async (o: Overview | null, what: 'servers' | 'clients' | 'all') => {
    if (!o) return
    if (what !== 'clients') {
      o.servers.forEach((s) =>
        api<ServerLive>(`/api/frp/servers/${s.id}/live`)
          .then((l) => setServerLive((m) => ({ ...m, [s.id]: l })))
          .catch((e) => setServerLive((m) => ({ ...m, [s.id]: { error: e.message } }))),
      )
    }
    if (what !== 'servers') {
      o.clients.forEach((c) =>
        api<ClientLive>(`/api/frp/clients/${c.id}/live`)
          .then((l) => setClientLive((m) => ({ ...m, [c.id]: l })))
          .catch((e) => setClientLive((m) => ({ ...m, [c.id]: { state: 'unknown', error: e.message } }))),
      )
    }
  }, [])

  useEffect(() => {
    if (active) refresh()
  }, [active, refresh])

  return { ov, err, refresh, serverLive, clientLive, refreshLive }
}

export type FrpData = ReturnType<typeof useFrp>

function useLivePolling(data: FrpData, active: boolean, what: 'servers' | 'clients' | 'all') {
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
    <div className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className={`flex max-h-[90vh] w-full ${wide ? 'max-w-3xl' : 'max-w-lg'} flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl`}>
        <div className="flex items-center justify-between border-b border-hairline-soft px-5 py-3.5">
          <span className="font-semibold text-ink">{title}</span>
          <button onClick={onClose} className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink">
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto p-5 text-xs">{children}</div>
      </div>
    </div>
  )
}

/** Picks a managed host (Linux; macOS too for frpc), then opens the deploy module's frps / frpc install dialog. */
function HostPicker({ mode, exclude, onClose }: { mode: 'frps' | 'frpc'; exclude: Set<string>; onClose: () => void }) {
  const [hosts, setHosts] = useState<Host[] | null>(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    api<Host[]>('/api/hosts')
      .then((hs) => setHosts(mode === 'frpc' ? hs : hs.filter((h) => h.os_family !== 'darwin')))
      .catch((e) => setErr(e.message))
  }, [mode])
  const pick = (h: Host) => {
    onClose()
    openDeployHost({ kind: 'frp', mode, hostId: h.id, from: { module: 'tailscale', tab: mode === 'frps' ? 'frp-servers' : 'frp-clients' } })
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
        {hosts?.map((h) => (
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
              title="在 部署 · 机器 中查看"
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

function LoadingOrError({ data }: { data: FrpData }) {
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
  return <Loader2 className="h-5 w-5 animate-spin text-muted" />
}

// ---------- servers ----------

export function FrpServersTab({ data, active }: { data: FrpData; active: boolean }) {
  const { notify, confirm } = useShell()
  const [picker, setPicker] = useState(false)
  const [addExternal, setAddExternal] = useState(false)
  const [editAddr, setEditAddr] = useState<FrpServer | null>(null)
  const [settings, setSettings] = useState<FrpServer | null>(null)
  const [viewConfig, setViewConfig] = useState<FrpServer | null>(null)
  const [enabling, setEnabling] = useState('')
  useLivePolling(data, active, 'servers')
  const { ov, serverLive } = data
  if (!ov) return <LoadingOrError data={data} />

  const enableAPI = async (s: FrpServer) => {
    setEnabling(s.id)
    try {
      await api(`/api/frp/servers/${s.id}/enable-api`, { method: 'POST' })
      notify('已开启管理 API')
      data.refresh()
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setEnabling('')
    }
  }

  const serviceLabel = (svc: string) =>
    svc.startsWith('docker:') ? `容器 ${svc.slice(7)}` : svc.startsWith('systemd:') ? svc.slice(8) : svc.startsWith('launchd:') ? `launchd ${svc.slice(8)}` : svc === 'process' ? '独立进程' : svc

  const remove = (s: FrpServer) =>
    confirm({
      title: `删除服务端 ${serverLabel(s)}`,
      description:
        s.client_count > 0
          ? `还有 ${s.client_count} 个客户端连接到它，请先删除这些客户端。`
          : s.managed
            ? '从 Dashbord 中移除该服务端记录。'
            : s.external
              ? '只移除 Dashbord 中的外部服务端记录。'
              : '这是接管的服务端：只移除 Dashbord 中的记录，机器上的 frps 不受影响。',
      options: s.managed ? [{ id: 'uninstall', label: '同时在机器上停止并卸载 frps', hint: '配置文件保留为 frps.toml.removed', danger: true }] : [],
      confirmLabel: '删除',
      danger: true,
      onConfirm: async (checked) => {
        try {
          await api(`/api/frp/servers/${s.id}${checked.uninstall ? '?uninstall=1' : ''}`, { method: 'DELETE' })
          notify('已删除服务端')
          data.refresh()
        } catch (e: any) {
          notify(e.message, true)
        }
      },
    })

  return (
    <Page>
      <PageHeader
        title="frp 服务端"
        description="部署在公网机器上的 frps。本机或其他机器上的 frpc 连接它，把内网端口暴露到公网，访问者无需安装任何客户端。"
        actions={
          <>
            <button className="ui-btn" onClick={() => data.refreshLive(ov, 'servers')}>
              <RefreshCw className="h-3.5 w-3.5" /> 刷新
            </button>
            <button className="ui-btn" onClick={() => setAddExternal(true)}>
              <Globe className="h-3.5 w-3.5" /> 添加外部服务端
            </button>
            <button className="ui-btn ui-btn-primary" onClick={() => setPicker(true)}>
              <Plus className="h-3.5 w-3.5" /> 安装 frps
            </button>
          </>
        }
      />
      {ov.servers.length === 0 ? (
        <EmptyState
          icon={Server}
          title="还没有 frp 服务端"
          description="frp 和 Tailscale 互补：Tailscale 让你自己的设备互相访问（访问端也要装客户端），frp 把某个端口直接暴露到公网，适合给别人看 demo、接收 webhook、对外开放 NAS 等。可以在公网机器上安装 frps，或直接登记一台已有的外部 frps。"
          action={
            <div className="flex flex-wrap justify-center gap-2">
              <button className="ui-btn" onClick={() => setAddExternal(true)}>
                <Globe className="h-3.5 w-3.5" /> 添加外部服务端
              </button>
              <button className="ui-btn ui-btn-primary" onClick={() => setPicker(true)}>
                <Plus className="h-3.5 w-3.5" /> 安装 frps
              </button>
            </div>
          }
        />
      ) : (
        <div className="space-y-4">
          {ov.servers.map((s) => {
            const live = serverLive[s.id]
            const online = live?.proxies?.filter((p) => p.status === 'online').length ?? 0
            return (
              <Card
                key={s.id}
                title={
                  <span className="flex items-center gap-2">
                    {s.external ? <Globe className="h-4 w-4 text-muted" /> : <Server className="h-4 w-4 text-muted" />}
                    <ServerName s={s} />
                    <span className="font-mono text-[12px] font-normal text-muted">
                      {s.addr}:{s.bind_port}
                    </span>
                  </span>
                }
                description={
                  <span className="flex flex-wrap gap-1.5">
                    {s.external ? (
                      <Pill tone="neutral" title="从本机 frpc 配置中导入，Dashbord 无法登录它所在的机器">
                        外部 · 仅记录连接信息
                      </Pill>
                    ) : (
                      !s.managed && (
                        <Pill tone="warn" title={`沿用原有配置 ${s.config_path || '未知'} 与原服务；可在「配置」中修改，未涉及的设置原样保留`}>
                          已接管 · {serviceLabel(s.service)}
                        </Pill>
                      )
                    )}
                    {s.version && <Tag mono>v{s.version}</Tag>}
                    {s.secret_unreadable ? (
                      <Pill tone="warn" title="本地 master.key 无法解密该服务端的 Token / 管理密码（例如数据迁移自另一台机器）">
                        密钥无法解密
                      </Pill>
                    ) : (
                      s.has_token === false && <Tag>无 Token</Tag>
                    )}
                    {s.subdomain_host ? <Tag mono>*.{s.subdomain_host}</Tag> : <Tag>未启用 HTTP 子域名</Tag>}
                    {s.allow_ports && <Tag mono>端口 {s.allow_ports}</Tag>}
                    <Tag>{s.client_count} 个客户端</Tag>
                  </span>
                }
                actions={
                  <RowMenu
                    items={
                      s.external
                        ? [
                            { label: '修改连接信息', icon: Pencil, onClick: () => setEditAddr(s) },
                            { label: '删除记录', icon: Trash2, danger: true, separator: true, onClick: () => remove(s) },
                          ]
                        : [
                      { label: '配置', icon: Settings2, onClick: () => setSettings(s) },
                      { label: '查看配置文件', icon: FileCode2, onClick: () => setViewConfig(s) },
                      { label: !s.host_name ? '修改连接信息' : '修改客户端连接地址', icon: Pencil, onClick: () => setEditAddr(s) },
                      ...(!s.managed && !s.dashboard_port ? [{ label: '开启管理 API', icon: Gauge, onClick: () => enableAPI(s) }] : []),
                      s.managed
                        ? { label: '重新安装 / 升级', icon: RotateCw, onClick: () => openDeployHost({ kind: 'frp', mode: 'frps', hostId: s.host_id, from: FRP_SERVERS }) }
                        : { label: '转为 Dashbord 管理', icon: ShieldCheck, onClick: () => openDeployHost({ kind: 'frp', mode: 'frps', hostId: s.host_id, from: FRP_SERVERS }) },
                      { label: s.managed ? '删除' : '删除记录', icon: Trash2, danger: true, separator: true, onClick: () => remove(s) },
                          ]
                    }
                  />
                }
              >
                {s.secret_unreadable && (
                  <div className="mb-3">
                    <Notice tone="warn">
                      无法解密该服务端的 Token 与管理密码（可能来自另一台机器的数据库），客户端将无法通过认证。
                      {(s.external || !s.host_name) && (
                        <button type="button" className="ml-2 text-tone-info underline" onClick={() => setEditAddr(s)}>
                          重新填写 Token
                        </button>
                      )}
                    </Notice>
                  </div>
                )}
                {s.external ? (
                  <Notice tone={s.has_token === false && !s.secret_unreadable ? 'warn' : 'info'}>
                    {s.has_token === false && !s.secret_unreadable ? (
                      <>
                        外部服务端当前未记录 Token；若服务端开启了 Token 认证，客户端将无法连接。
                        <button type="button" className="ml-2 text-tone-info underline" onClick={() => setEditAddr(s)}>
                          补充 Token
                        </button>
                      </>
                    ) : (
                      '外部服务端：Dashbord 只记录地址、端口和 Token，用来生成客户端配置；不显示在线状态。若它在你的某台机器上，可以在「部署」中添加这台机器，再在服务端页接管它。'
                    )}
                  </Notice>
                ) : !s.dashboard_port ? (
                  <Notice tone="info">
                    该 frps 未开启管理 API，无法显示在线客户端与流量；隧道照常可用。
                    <button className="ml-2 text-tone-info underline" disabled={enabling === s.id} onClick={() => enableAPI(s)}>
                      {enabling === s.id ? '正在开启...' : '开启（仅 127.0.0.1）'}
                    </button>
                  </Notice>
                ) : live?.error ? (
                  <Notice tone="error">{live.error}</Notice>
                ) : !live ? (
                  <Loader2 className="h-4 w-4 animate-spin text-muted" />
                ) : (
                  <div className="space-y-3">
                  <StatGrid cols={4}>
                    <StatTile label="在线客户端" value={live.info?.clientCounts ?? 0} tone="info" />
                    <StatTile label="在线隧道" value={online} hint={`共 ${live.proxies?.length ?? 0} 条`} tone="ok" />
                    <StatTile label="当前连接" value={live.info?.curConns ?? 0} />
                    <StatTile
                      label="累计流量"
                      value={formatBytes((live.info?.totalTrafficIn ?? 0) + (live.info?.totalTrafficOut ?? 0))}
                      hint={`入 ${formatBytes(live.info?.totalTrafficIn ?? 0)} · 出 ${formatBytes(live.info?.totalTrafficOut ?? 0)}`}
                    />
                  </StatGrid>
                  <ServerProxyList live={live} />
                  </div>
                )}
                {!s.external && (
                  <div className="mt-3">
                    <ConnectGuide s={s} live={live && !live.error ? live : undefined} />
                  </div>
                )}
              </Card>
            )
          })}
        </div>
      )}
      {picker && <HostPicker mode="frps" exclude={new Set(ov.servers.filter((s) => !s.external).map((s) => s.host_id))} onClose={() => setPicker(false)} />}
      {addExternal && <ExternalServerModal onClose={() => setAddExternal(false)} onSaved={data.refresh} />}
      {editAddr && <AddrEditor server={editAddr} onClose={() => setEditAddr(null)} onSaved={data.refresh} />}
      {settings && <ServerSettingsModal server={settings} onClose={() => setSettings(null)} onSaved={data.refresh} />}
      {viewConfig && <ServerConfigViewer server={viewConfig} onClose={() => setViewConfig(null)} />}
    </Page>
  )
}

function ExternalServerModal({ onClose, onSaved }: { onClose: () => void; onSaved: () => void }) {
  const { notify } = useShell()
  const [addr, setAddr] = useState('')
  const [port, setPort] = useState('7000')
  const [token, setToken] = useState('')
  const [sub, setSub] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const save = async () => {
    setBusy(true)
    setErr('')
    try {
      await api('/api/frp/servers/external', {
        method: 'POST',
        body: JSON.stringify({ addr: addr.trim(), bind_port: Number(port) || 7000, token: token.trim(), subdomain_host: sub.trim() }),
      })
      notify('已添加外部服务端')
      onSaved()
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal title="添加外部 frps 服务端" onClose={busy ? () => {} : onClose}>
      <fieldset disabled={busy} className="space-y-3">
        <p className="text-muted">登记一台不在本机 Dashbord「部署 · 机器」里的 frps（仅保存连接信息，用来安装与管理本机或远程 frpc）。</p>
        <div className="grid grid-cols-3 gap-3">
          <div className="col-span-2">
            <label className="ui-label">服务端地址（IP 或域名）</label>
            <input className="ui-input font-mono" value={addr} onChange={(e) => setAddr(e.target.value)} placeholder="frp.example.com 或 1.2.3.4" />
          </div>
          <div>
            <label className="ui-label">监听端口</label>
            <input className="ui-input font-mono" value={port} onChange={(e) => setPort(e.target.value)} />
          </div>
        </div>
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label className="ui-label">Token（可选）</label>
            <input className="ui-input font-mono" type="password" autoComplete="new-password" value={token} onChange={(e) => setToken(e.target.value)} placeholder="服务端 auth.token" />
          </div>
          <div>
            <label className="ui-label">HTTP 子域名根域（可选）</label>
            <input className="ui-input font-mono" value={sub} onChange={(e) => setSub(e.target.value)} placeholder="服务端的 subDomainHost" />
          </div>
        </div>
        {err && <Notice tone="error">{err}</Notice>}
      </fieldset>
      <div className="mt-4 flex justify-end">
        <button className="ui-btn ui-btn-primary" disabled={busy || !addr.trim()} onClick={save}>
          {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />} 添加
        </button>
      </div>
    </Modal>
  )
}

function AddrEditor({ server, onClose, onSaved }: { server: FrpServer; onClose: () => void; onSaved: () => void }) {
  const { notify } = useShell()
  const editConn = server.external || !server.host_name
  const [addr, setAddr] = useState(server.addr)
  const [port, setPort] = useState(String(server.bind_port))
  const [token, setToken] = useState('')
  const [sub, setSub] = useState(server.subdomain_host)
  const [busy, setBusy] = useState(false)
  const save = async () => {
    setBusy(true)
    try {
      const body = editConn ? { addr, bind_port: Number(port) || 0, token, subdomain_host: sub } : { addr }
      const r = await api<{ warning?: string }>(`/api/frp/servers/${server.id}`, { method: 'PUT', body: JSON.stringify(body) })
      notify(r.warning || '已保存，并已更新所有客户端配置', Boolean(r.warning))
      onSaved()
      onClose()
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal title={editConn ? '修改服务端连接信息' : '修改客户端连接地址'} onClose={onClose}>
      <div className="space-y-3">
        <div className="grid grid-cols-3 gap-3">
          <div className={editConn ? 'col-span-2' : 'col-span-3'}>
            <label className="ui-label">地址（IP 或域名）</label>
            <input className="ui-input font-mono" value={addr} onChange={(e) => setAddr(e.target.value)} />
          </div>
          {editConn && (
            <div>
              <label className="ui-label">端口</label>
              <input className="ui-input font-mono" value={port} onChange={(e) => setPort(e.target.value)} />
            </div>
          )}
        </div>
        {editConn && (
          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="ui-label">Token</label>
              <input
                className="ui-input font-mono"
                type="password"
                autoComplete="new-password"
                value={token}
                onChange={(e) => setToken(e.target.value)}
                placeholder={server.has_token ? '留空不修改' : '当前无 Token，若服务端需认证请填写'}
              />
            </div>
            <div>
              <label className="ui-label">子域名根域（可选）</label>
              <input className="ui-input font-mono" value={sub} onChange={(e) => setSub(e.target.value)} placeholder="服务端的 subDomainHost" />
            </div>
          </div>
        )}
      </div>
      <p className="mt-2 text-muted">
        {editConn ? '这里只修改 Dashbord 的记录（服务端本身不受影响），' : ''}保存后会向连接到该服务端的 Dashbord 客户端重新下发配置。
      </p>
      <div className="mt-4 flex justify-end">
        <button className="ui-btn ui-btn-primary" disabled={busy} onClick={save}>
          {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 保存
        </button>
      </div>
    </Modal>
  )
}

// ---------- clients ----------

export function FrpClientsTab({ data, active }: { data: FrpData; active: boolean }) {
  const { notify, confirm } = useShell()
  const [picker, setPicker] = useState(false)
  const [localForm, setLocalForm] = useState(false)
  const [importing, setImporting] = useState(false)
  const [settingsOf, setSettingsOf] = useState<FrpClient | null>(null)
  const [extraOf, setExtraOf] = useState<FrpClient | null>(null)
  const [config, setConfig] = useState<{ client: FrpClient; path: string; config: string } | null>(null)
  const [busy, setBusy] = useState('')
  useLivePolling(data, active, 'clients')
  const { ov, clientLive } = data
  if (!ov) return <LoadingOrError data={data} />
  const hasLocal = ov.clients.some((c) => c.local)

  const act = async (c: FrpClient, key: string, fn: () => Promise<any>, ok?: string) => {
    setBusy(c.id + key)
    try {
      const r = await fn()
      notify(r?.warning || r?.note || ok || '完成', Boolean(r?.warning))
      data.refreshLive(ov, 'clients')
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy('')
    }
  }
  const control = (c: FrpClient, action: string) =>
    act(c, action, () => api(`/api/frp/clients/${c.id}/control`, { method: 'POST', body: JSON.stringify({ action }) }), '已执行')
  const showConfig = async (c: FrpClient) => {
    try {
      const r = await api<{ path: string; config: string }>(`/api/frp/clients/${c.id}/config`)
      setConfig({ client: c, ...r })
    } catch (e: any) {
      notify(e.message, true)
    }
  }
  const remove = (c: FrpClient) => {
    const n = ov.proxies.filter((p) => p.client_id === c.id).length
    confirm({
      title: `删除客户端 ${clientLabel(c)}`,
      description: `从 Dashbord 中移除该客户端及其 ${n} 条隧道记录。`,
      options: [{ id: 'uninstall', label: '同时停止并卸载 frpc', hint: '配置文件保留为 frpc.toml.removed', danger: true }],
      confirmLabel: '删除',
      danger: true,
      onConfirm: async (checked) => {
        try {
          const r = await api<{ warning?: string }>(`/api/frp/clients/${c.id}${checked.uninstall ? '?uninstall=1' : ''}`, { method: 'DELETE' })
          notify(r?.warning || '已删除客户端', Boolean(r?.warning))
          data.refresh()
        } catch (e: any) {
          notify(e.message, true)
        }
      },
    })
  }

  return (
    <Page>
      <PageHeader
        title="frp 客户端"
        description="客户端 = 运行在某台机器上的 frpc 程序，每台机器一个，负责连接服务端；隧道是它上面的一条条端口映射。在「隧道」页新建时选择还没装客户端的机器会自动安装。"
        actions={
          <>
            <button className="ui-btn" onClick={() => data.refreshLive(ov, 'clients')}>
              <RefreshCw className="h-3.5 w-3.5" /> 刷新
            </button>
            <button className="ui-btn" onClick={() => setPicker(true)}>
              <Server className="h-3.5 w-3.5" /> 远程机器安装
            </button>
            <button
              className="ui-btn"
              disabled={hasLocal || Boolean(ov.local_unsupported)}
              title={ov.local_unsupported || (hasLocal ? '本机已有 Dashbord 管理的 frpc；如需改为导入，请先删除它' : '本机已经装了 frpc？导入它的配置，继续使用已安装的 frpc')}
              onClick={() => setImporting(true)}
            >
              <FileInput className="h-3.5 w-3.5" /> 导入本机已有 frpc
            </button>
            <button
              className="ui-btn ui-btn-primary"
              disabled={Boolean(ov.local_unsupported)}
              title={ov.local_unsupported || undefined}
              onClick={() => setLocalForm(true)}
            >
              <Laptop className="h-3.5 w-3.5" /> {hasLocal ? '重装本机 frpc' : '本机安装 frpc'}
            </button>
          </>
        }
      />
      {ov.servers.length === 0 && (
        <Notice tone="info">
          当前还没有登记 frps 服务端：可以直接点「本机安装 frpc」或「远程机器安装」在表单里填写外部服务端地址；也可以在「服务端」页安装 / 添加外部服务端，或「导入本机已有 frpc」。
        </Notice>
      )}
      {ov.clients.length === 0 ? (
        <EmptyState
          icon={Laptop}
          title="还没有客户端"
          description="在本机或远程机器上直接安装 frpc（支持连接已登记或外部 frps），或导入本机已有的 frpc 后，就可以在「隧道」页添加端口映射。"
          action={
            <div className="flex flex-wrap justify-center gap-2">
              {!ov.local_unsupported && (
                <>
                  <button className="ui-btn ui-btn-primary" onClick={() => setLocalForm(true)}>
                    <Laptop className="h-3.5 w-3.5" /> 本机安装 frpc
                  </button>
                  <button className="ui-btn" onClick={() => setImporting(true)}>
                    <FileInput className="h-3.5 w-3.5" /> 导入本机已有 frpc
                  </button>
                </>
              )}
              <button className="ui-btn" onClick={() => setPicker(true)}>
                <Server className="h-3.5 w-3.5" /> 远程机器安装
              </button>
            </div>
          }
        />
      ) : (
        <div className="ui-card overflow-x-auto">
          <table className="ui-table min-w-[760px]">
            <thead>
              <tr>
                <th>客户端</th>
                <th>服务端</th>
                <th>状态</th>
                <th>隧道</th>
                <th className="text-right">操作</th>
              </tr>
            </thead>
            <tbody>
              {ov.clients.map((c) => {
                const live = clientLive[c.id]
                const st = CLIENT_STATE[live?.state || 'unknown']
                const total = ov.proxies.filter((p) => p.client_id === c.id && p.enabled && p.type !== 'visitor').length
                const running = live?.proxies?.filter((p) => p.status === 'running').length ?? 0
                const isRunning = live?.state === 'running'
                return (
                  <tr key={c.id}>
                    <td>
                      <div className="flex items-center gap-2">
                        {c.local ? <Laptop className="h-4 w-4 text-muted" /> : <Server className="h-4 w-4 text-muted" />}
                        <ClientName c={c} className="font-medium text-ink" />
                        {c.name ? <Tag mono>{c.name}</Tag> : <Tag>无 user 前缀</Tag>}
                        {c.version && <Tag mono>v{c.version}</Tag>}
                        {c.bin_path && (
                          <span title={`使用已安装的 ${c.bin_path}`}>
                            <Tag mono>{c.bin_path}</Tag>
                          </span>
                        )}
                        {c.extra && (
                          <span title="导入时保留的原有配置（visitor、插件、传输选项等），原样写入 frpc.toml">
                            <Tag>含保留配置</Tag>
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="font-mono text-[12px] text-muted">
                      {(() => {
                        const srv = ov.servers.find((s) => s.id === c.server_id)
                        if (!srv || srv.external) return c.server_addr
                        return (
                          <>
                            <ServerName s={srv} />
                            <span className="ml-1">({c.server_addr})</span>
                          </>
                        )
                      })()}
                    </td>
                    <td>
                      {!live ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin text-muted" />
                      ) : (
                        <span title={live.error}>
                          <Pill tone={live.error && isRunning ? 'warn' : st.tone} dot>
                            {st.label}
                          </Pill>
                        </span>
                      )}
                    </td>
                    <td className="tabular-nums">
                      {isRunning ? (
                        <span className={running < total ? 'text-tone-warn' : 'text-body'}>
                          {running}/{total} 在线
                        </span>
                      ) : (
                        <span className="text-muted">{total} 条</span>
                      )}
                    </td>
                    <td>
                      <div className="flex items-center justify-end gap-1">
                        {isRunning ? (
                          <button className="ui-icon-btn" title="停止" disabled={busy !== ''} onClick={() => control(c, 'stop')}>
                            {busy === c.id + 'stop' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Square className="h-4 w-4" />}
                          </button>
                        ) : (
                          <button className="ui-icon-btn" title="启动" disabled={busy !== ''} onClick={() => control(c, 'start')}>
                            {busy === c.id + 'start' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                          </button>
                        )}
                        <RowMenu
                          items={[
                            { label: '配置', icon: Settings2, onClick: () => setSettingsOf(c) },
                            { label: '查看 frpc.toml', icon: FileCode2, onClick: () => showConfig(c) },
                            {
                              label: '重新推送配置',
                              icon: Upload,
                              onClick: () => act(c, 'apply', () => api(`/api/frp/clients/${c.id}/apply`, { method: 'POST' })),
                            },
                            { label: '重启', icon: RotateCw, onClick: () => control(c, 'restart') },
                            { label: '附加配置（TOML）', icon: SquarePen, onClick: () => setExtraOf(c) },
                            ...(c.local
                              ? []
                              : [{ label: '重新安装', icon: RotateCw, onClick: () => openDeployHost({ kind: 'frp', mode: 'frpc', hostId: c.host_id, from: FRP_CLIENTS }) }]),
                            { label: '删除', icon: Trash2, danger: true, separator: true, onClick: () => remove(c) },
                          ]}
                        />
                      </div>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      {picker && <HostPicker mode="frpc" exclude={new Set(ov.clients.map((c) => c.host_id))} onClose={() => setPicker(false)} />}
      {localForm && <LocalInstall servers={ov.servers} current={ov.clients.find((c) => c.local)} onClose={() => setLocalForm(false)} onDone={data.refresh} />}
      {importing && <LocalImportModal onClose={() => setImporting(false)} onDone={data.refresh} />}
      {settingsOf && <ClientSettingsModal client={settingsOf} servers={ov.servers} onClose={() => setSettingsOf(null)} onSaved={data.refresh} />}
      {extraOf && <ClientExtraEditor client={extraOf} label={<ClientName c={extraOf} />} onClose={() => setExtraOf(null)} onSaved={data.refresh} />}
      {config && (
        <Modal title={<>frpc 配置 · <ClientName c={config.client} /></>} onClose={() => setConfig(null)} wide>
          <div className="mb-2 font-mono text-muted">{config.path}</div>
          <pre className="overflow-auto rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[12px] leading-relaxed text-body">{config.config}</pre>
          <p className="mt-2 text-muted">该文件由 Dashbord 生成，可在客户端菜单「配置」中以表单修改参数，隧道请在「隧道」页修改；Token 与密码已隐藏。</p>
        </Modal>
      )}
    </Page>
  )
}

function LocalInstall({ servers, current, onClose, onDone }: { servers: FrpServer[]; current?: FrpClient; onClose: () => void; onDone: () => void }) {
  const { notify } = useShell()
  const [serverMode, setServerMode] = useState<'existing' | 'external'>(servers.length > 0 ? 'existing' : 'external')
  const [serverId, setServerId] = useState(current?.server_id || servers[0]?.id || '')
  const [extAddr, setExtAddr] = useState('')
  const [extPort, setExtPort] = useState('7000')
  const [extToken, setExtToken] = useState('')
  const [extSub, setExtSub] = useState('')
  const [name, setName] = useState(current ? current.name : 'local')
  const [adminPort, setAdminPort] = useState(String(current?.admin_port || 7400))
  const [version, setVersion] = useState('latest')
  const [bin, setBin] = useState(current?.bin_path || '')
  const [binaries, setBinaries] = useState<LocalDetection['binaries'] | null>(null)
  const [busy, setBusy] = useState(false)
  const [log, setLog] = useState<string[]>([])
  const [err, setErr] = useState('')
  useEffect(() => {
    api<LocalDetection>('/api/frp/local/detect')
      .then((d) => setBinaries(d.binaries))
      .catch(() => setBinaries([]))
  }, [])
  const known = (binaries || []).some((b) => b.path === bin)
  const selectedServer = serverMode === 'existing' ? servers.find((s) => s.id === serverId) : undefined
  const canInstall = serverMode === 'existing' ? Boolean(serverId) : Boolean(extAddr.trim())
  const install = async () => {
    setBusy(true)
    setErr('')
    setLog([bin ? '正在安装...' : '正在安装，下载 frp 可能需要一点时间...'])
    try {
      const payload =
        serverMode === 'existing'
          ? { server_id: serverId, name, admin_port: Number(adminPort) || 7400, version, bin_path: bin.trim() }
          : {
              external_server: { addr: extAddr.trim(), bind_port: Number(extPort) || 7000, token: extToken.trim(), subdomain_host: extSub.trim() },
              name,
              admin_port: Number(adminPort) || 7400,
              version,
              bin_path: bin.trim(),
            }
      const r = await api<{ log: string[] }>('/api/frp/clients/local', {
        method: 'POST',
        body: JSON.stringify(payload),
      })
      setLog(r.log)
      notify('本机 frpc 已安装')
      onDone()
    } catch (e: any) {
      setErr(e.message)
      setLog([])
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal title={current ? '重装本机 frpc' : '本机安装 frpc'} onClose={busy ? () => {} : onClose}>
      <fieldset disabled={busy} className="space-y-3">
        <p className="text-muted">
          以用户服务运行（Linux: systemd --user，macOS: LaunchAgent），不需要 root。{current && '已有隧道会保留。'}
        </p>
        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <label className="ui-label mb-0">连接到服务端</label>
            {servers.length > 0 && (
              <Segmented
                value={serverMode}
                onChange={setServerMode}
                options={[
                  { value: 'existing', label: '已有服务端' },
                  { value: 'external', label: '填写外部服务端' },
                ]}
              />
            )}
          </div>
          {serverMode === 'existing' ? (
            <>
              <select className="ui-input" value={serverId} onChange={(e) => setServerId(e.target.value)}>
                {servers.map((s) => (
                  <option key={s.id} value={s.id}>
                    {serverLabel(s)} · {s.addr}:{s.bind_port}
                  </option>
                ))}
              </select>
              {selectedServer && selectedServer.has_token === false && (
                <div className="mt-2">
                  <Notice tone="warn">
                    {selectedServer.secret_unreadable
                      ? '该服务端的密钥无法解密（可能来自其他机器的数据），安装后的 frpc 不会写入 Token，可能无法连上服务端。建议先在「服务端」页补充 Token 或重新接管。'
                      : '该服务端记录没有 Token，安装后的 frpc 不会写入 auth.token；若服务端开启了 Token 认证将无法连接，请先在「服务端」页补充 Token。'}
                  </Notice>
                </div>
              )}
            </>
          ) : (
            <div className="space-y-2.5 rounded-lg border border-hairline-soft bg-surface p-3">
              <div className="grid grid-cols-3 gap-2.5">
                <div className="col-span-2">
                  <label className="ui-label">服务端地址（IP 或域名）</label>
                  <input className="ui-input font-mono" value={extAddr} onChange={(e) => setExtAddr(e.target.value)} placeholder="frp.example.com 或 1.2.3.4" />
                </div>
                <div>
                  <label className="ui-label">端口</label>
                  <input className="ui-input font-mono" value={extPort} onChange={(e) => setExtPort(e.target.value)} />
                </div>
              </div>
              <div className="grid grid-cols-2 gap-2.5">
                <div>
                  <label className="ui-label">Token（可选）</label>
                  <input
                    className="ui-input font-mono"
                    type="password"
                    autoComplete="new-password"
                    value={extToken}
                    onChange={(e) => setExtToken(e.target.value)}
                    placeholder="服务端 auth.token"
                  />
                </div>
                <div>
                  <label className="ui-label">HTTP 子域名根域（可选）</label>
                  <input className="ui-input font-mono" value={extSub} onChange={(e) => setExtSub(e.target.value)} placeholder="如 frp.example.com" />
                </div>
              </div>
              <div className="text-[12px] text-muted">安装成功后会自动登记为外部服务端，之后可在「服务端」页修改连接信息，在客户端菜单「配置」中以表单调整高级参数。</div>
            </div>
          )}
        </div>
        <div>
          <label className="ui-label">frpc 程序</label>
          <select className="ui-input" value={known || !bin ? bin : '__custom'} onChange={(e) => setBin(e.target.value === '__custom' ? bin || '/' : e.target.value)}>
            <option value="">下载官方版本到 Dashbord 数据目录</option>
            {(binaries || []).map((b) => (
              <option key={b.path} value={b.path} disabled={!b.usable}>
                使用已安装的 {b.path}
                {b.version ? ` (v${b.version})` : ''}
                {!b.usable ? ' — 版本过旧，需 ≥ 0.52' : ''}
              </option>
            ))}
            <option value="__custom">其他路径...</option>
          </select>
          {binaries === null && <div className="mt-1 text-[12px] text-muted">正在查找已安装的 frpc...</div>}
          {bin && !known && (
            <input className="ui-input mt-2 font-mono" value={bin} onChange={(e) => setBin(e.target.value)} placeholder="/opt/homebrew/bin/frpc" />
          )}
        </div>
        <div className="grid grid-cols-3 gap-3">
          <div>
            <label className="ui-label">客户端标识（user）</label>
            <input className="ui-input font-mono" value={name} onChange={(e) => setName(e.target.value)} placeholder="留空 = 不加前缀" />
          </div>
          <div>
            <label className="ui-label">本地管理端口</label>
            <input className="ui-input font-mono" value={adminPort} onChange={(e) => setAdminPort(e.target.value)} />
          </div>
          <div>
            <label className="ui-label">frp 版本</label>
            <input className="ui-input font-mono" value={bin ? '使用已安装的' : version} disabled={Boolean(bin)} onChange={(e) => setVersion(e.target.value)} />
          </div>
        </div>
      </fieldset>
      {log.length > 0 && (
        <pre className="mt-3 max-h-48 overflow-auto rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[12px] text-body">{log.join('\n')}</pre>
      )}
      {err && <div className="mt-3 whitespace-pre-wrap text-tone-error">{err}</div>}
      <div className="mt-4 flex justify-end gap-2">
        {log.length > 0 && !busy && !err ? (
          <button className="ui-btn ui-btn-primary" onClick={onClose}>
            完成
          </button>
        ) : (
          <button className="ui-btn ui-btn-primary" disabled={busy || !canInstall} onClick={install}>
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Laptop className="h-3.5 w-3.5" />} 安装
          </button>
        )}
      </div>
    </Modal>
  )
}

// ---------- tunnels ----------

export function FrpTunnelsTab({ data, active }: { data: FrpData; active: boolean }) {
  const { notify, confirm } = useShell()
  const [editing, setEditing] = useState<Partial<FrpProxy> | null>(null)
  const [busy, setBusy] = useState('')
  useLivePolling(data, active, 'clients')
  const { ov, clientLive } = data
  const serverOf = useMemo(() => {
    const m: Record<string, FrpServer | undefined> = {}
    ov?.clients.forEach((c) => (m[c.id] = ov.servers.find((s) => s.id === c.server_id)))
    return m
  }, [ov])
  if (!ov) return <LoadingOrError data={data} />
  const clientOf = (id: string) => ov.clients.find((c) => c.id === id)

  const status = (p: FrpProxy) => {
    const c = clientOf(p.client_id)
    const live = clientLive[p.client_id]
    if (!p.enabled) return { label: '已停用', tone: 'neutral' as Tone, title: '' }
    if (!live) return null
    if (live.state !== 'running') return { label: `客户端${CLIENT_STATE[live.state].label}`, tone: 'neutral' as Tone, title: '' }
    const s = live.proxies?.find((x) => x.name === p.name || x.name === `${c?.name}.${p.name}`)
    if (p.type === 'visitor') {
      const t = ov.proxies.find((x) => x.id === p.target_id)
      if (!t) return { label: '目标已删除', tone: 'error' as Tone, title: '' }
      if (!t.enabled) return { label: '目标已停用', tone: 'warn' as Tone, title: '' }
      return { label: '已就绪', tone: 'ok' as Tone, title: `在${c?.name || '客户端'}上连接 ${p.local_ip}:${p.bind_port}` }
    }
    if (!s) return { label: '未加载', tone: 'warn' as Tone, title: '客户端尚未加载这条隧道，可在客户端页「重新推送配置」' }
    const pr = live.probes?.[p.id]
    if (s.status === 'running' && pr && !pr.ok && !pr.unknown)
      return { label: '本地服务未响应', tone: 'warn' as Tone, title: `隧道已连上服务端，但 ${p.local_ip}:${p.local_port} ${pr.error || '无法连接'}；${pr.hint || ''}` }
    if (s.status === 'running') return { label: '在线', tone: 'ok' as Tone, title: s.remote_addr }
    return { label: s.status, tone: 'error' as Tone, title: s.err }
  }

  const toggle = async (p: FrpProxy) => {
    setBusy(p.id)
    try {
      const r = await api<{ note?: string; warning?: string }>(`/api/frp/proxies/${p.id}`, { method: 'PUT', body: JSON.stringify({ ...p, enabled: !p.enabled }) })
      notify(r.warning || (p.enabled ? '已停用' : '已启用'), Boolean(r.warning))
      await data.refresh()
      data.refreshLive(ov, 'clients')
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy('')
    }
  }
  const remove = (p: FrpProxy) =>
    confirm({
      title: `删除隧道 ${p.name}`,
      description: isP2P(p.type)
        ? `${p.name} 及它的 ${ov.proxies.filter((v) => v.target_id === p.id).length} 个访问端会一起删除。`
        : `${publicAddr(p, serverOf[p.client_id]) || p.name} 将立即停止对外提供访问。`,
      confirmLabel: '删除',
      danger: true,
      onConfirm: async () => {
        try {
          const r = await api<{ warning?: string }>(`/api/frp/proxies/${p.id}`, { method: 'DELETE' })
          notify(r.warning || '已删除', Boolean(r.warning))
          await data.refresh()
          data.refreshLive(ov, 'clients')
        } catch (e: any) {
          notify(e.message, true)
        }
      },
    })

  return (
    <Page>
      <PageHeader
        title="隧道"
        description="把某台机器的端口映射到服务端，每条隧道一个端口或域名。保存后自动写入该机器的 frpc 配置并热加载；失败会自动还原，并检查本地服务是否在运行。"
        actions={
          <button className="ui-btn ui-btn-primary" disabled={ov.servers.length === 0} onClick={() => setEditing({ client_id: ov.clients[0]?.id, type: 'tcp', enabled: true })}>
            <Plus className="h-3.5 w-3.5" /> 新建隧道
          </button>
        }
      />
      {ov.servers.length === 0 ? (
        <EmptyState
          icon={Cable}
          title="还没有服务端"
          description="隧道需要一台有公网 IP 的 frps 服务端，先添加一个。"
          action={
            <a href="#tailscale/frp-servers" className="ui-btn ui-btn-primary">
              <Server className="h-3.5 w-3.5" /> 去添加服务端
            </a>
          }
        />
      ) : ov.proxies.length === 0 ? (
        <EmptyState
          icon={Cable}
          title="还没有隧道"
          description="例如：TCP 隧道把本机 22 端口映射为 服务端:6022；HTTP 隧道把本机 3000 端口发布为 https://demo.你的域名。选择的机器还没装客户端（frpc）时会自动安装。"
          action={
            <button className="ui-btn ui-btn-primary" onClick={() => setEditing({ client_id: ov.clients[0]?.id, type: 'tcp', enabled: true })}>
              <Plus className="h-3.5 w-3.5" /> 新建隧道
            </button>
          }
        />
      ) : (
        <div className="ui-card overflow-x-auto">
          <table className="ui-table min-w-[860px]">
            <thead>
              <tr>
                <th>名称</th>
                <th>客户端</th>
                <th>本地</th>
                <th>公网地址</th>
                <th>状态</th>
                <th className="text-right">操作</th>
              </tr>
            </thead>
            <tbody>
              {ov.proxies.map((p) => {
                const c = clientOf(p.client_id)
                const addr = publicAddr(p, serverOf[p.client_id])
                const st = status(p)
                return (
                  <tr key={p.id} className={p.enabled ? '' : 'opacity-60'}>
                    <td>
                      <div className="flex items-center gap-2">
                        <span className="font-medium text-ink">{p.name}</span>
                        <Tag mono>{TYPE_LABEL[p.type] || p.type.toUpperCase()}</Tag>
                      </div>
                    </td>
                    <td className="text-muted">{c ? <ClientName c={c} /> : '—'}</td>
                    <td className="font-mono text-[12px]">
                      {p.type === 'visitor' ? `监听 ${p.local_ip}:${p.bind_port}` : `${p.local_ip}:${p.local_port}`}
                      {p.enabled && clientLive[p.client_id]?.probes?.[p.id]?.ok === false && !clientLive[p.client_id]?.probes?.[p.id]?.unknown && (
                        <div className="max-w-[260px] whitespace-normal font-sans text-[11px] leading-snug text-tone-warn">
                          {clientLive[p.client_id]?.probes?.[p.id]?.hint}
                        </div>
                      )}
                    </td>
                    <td className="font-mono text-[12px]">
                      {p.type === 'visitor' ? (
                        <VisitorTarget p={p} ov={ov} />
                      ) : isP2P(p.type) ? (
                        <span className="font-sans text-muted">
                          不开放公网端口，{ov.proxies.filter((v) => v.target_id === p.id).length} 个访问端
                        </span>
                      ) : p.type === 'http' && addr ? (
                        <a href={addr} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-tone-info hover:underline">
                          {addr.replace('https://', '')} <ExternalLink className="h-3 w-3" />
                        </a>
                      ) : (
                        <span className="text-body">{addr}</span>
                      )}
                    </td>
                    <td>
                      {st ? (
                        <span title={st.title}>
                          <Pill tone={st.tone} dot>
                            {st.label}
                          </Pill>
                        </span>
                      ) : (
                        <Loader2 className="h-3.5 w-3.5 animate-spin text-muted" />
                      )}
                    </td>
                    <td>
                      <div className="flex items-center justify-end gap-1">
                        <button className="ui-icon-btn" title="编辑" onClick={() => setEditing(p)}>
                          <Pencil className="h-4 w-4" />
                        </button>
                        <RowMenu
                          items={[
                            ...(isP2P(p.type)
                              ? [{ label: '添加访问端', icon: Plus, onClick: () => setEditing({ type: 'visitor', target_id: p.id, enabled: true }) }]
                              : []),
                            { label: p.enabled ? '停用' : '启用', icon: p.enabled ? Square : Play, disabled: busy === p.id, onClick: () => toggle(p) },
                            { label: '删除', icon: Trash2, danger: true, separator: true, onClick: () => remove(p) },
                          ]}
                        />
                      </div>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      {editing && (
        <TunnelEditor
          initial={editing}
          ov={ov}
          onClose={() => setEditing(null)}
          onSaved={async () => {
            await data.refresh()
            data.refreshLive(ov, 'clients')
          }}
        />
      )}
    </Page>
  )
}

/** Suggests the first free remote port of a server for a protocol. */
function suggestPort(ov: Overview, srv: FrpServer | undefined, type: string, selfId?: string): number {
  if (!srv) return 6000
  const [lo, hi] = srv.allow_ports ? srv.allow_ports.split('-').map(Number) : [6000, 65535]
  const clientIds = new Set(ov.clients.filter((c) => c.server_id === srv.id).map((c) => c.id))
  const used = new Set(ov.proxies.filter((p) => clientIds.has(p.client_id) && p.type === type && p.id !== selfId).map((p) => p.remote_port))
  for (let port = lo; port <= (hi || lo); port++) if (!used.has(port) && port !== srv.bind_port) return port
  return lo
}

/** Where a visitor points: the provider client and its P2P tunnel. */
function VisitorTarget({ p, ov }: { p: FrpProxy; ov: Overview }) {
  const t = ov.proxies.find((x) => x.id === p.target_id)
  const tc = t && ov.clients.find((c) => c.id === t.client_id)
  if (!t) return <span className="font-sans text-tone-error">目标隧道已删除</span>
  return (
    <span className="font-sans text-body">
      → {tc ? <ClientName c={tc} /> : '?'} · <span className="font-mono">{t.name}</span>（{t.local_ip}:{t.local_port}）
    </span>
  )
}

type EditorMode = 'tcp' | 'udp' | 'http' | 'p2p' | 'visitor'

interface Preset {
  key: string
  label: string
  hint: string
  mode: EditorMode
  name: string
  port: number
  p2p?: 'xtcp' | 'stcp'
}

const PRESETS: Preset[] = [
  { key: 'ssh', label: 'SSH', hint: 'TCP · 本地 22，公网端口登录', mode: 'tcp', name: 'ssh', port: 22 },
  { key: 'web', label: '网站 Web', hint: 'HTTPS 子域名 · 本地 3000', mode: 'http', name: 'web', port: 3000 },
  { key: 'rdp', label: '远程桌面', hint: 'TCP · Windows RDP 3389', mode: 'tcp', name: 'rdp', port: 3389 },
  { key: 'vnc', label: 'VNC / 屏幕共享', hint: 'TCP · 5900', mode: 'tcp', name: 'vnc', port: 5900 },
  { key: 'p2p-ssh', label: '点对点 SSH', hint: '不开放公网端口，只有访问端能连', mode: 'p2p', name: 'ssh-p2p', port: 22, p2p: 'xtcp' },
  { key: 'p2p-rdp', label: '点对点远程桌面', hint: '经服务器中转，稳定', mode: 'p2p', name: 'rdp-p2p', port: 3389, p2p: 'stcp' },
  { key: 'visitor', label: '访问点对点隧道', hint: '在这台机器上打开别处的 P2P 隧道', mode: 'visitor', name: '', port: 0 },
]

function modeOf(t?: FrpProxy['type']): EditorMode {
  if (t === 'stcp' || t === 'xtcp') return 'p2p'
  return (t || 'tcp') as EditorMode
}

/** First free local port among a client's visitors. */
function suggestBindPort(ov: Overview, clientId: string, selfId?: string): number {
  const used = new Set(ov.proxies.filter((p) => p.client_id === clientId && p.type === 'visitor' && p.id !== selfId).map((p) => p.bind_port))
  for (let port = 6000; port < 65535; port++) if (!used.has(port)) return port
  return 6000
}

/** A name for a tunnel left unnamed: the well-known service, else type + port. */
function defaultTunnelName(mode: EditorMode, type: string, port: string, target?: string): string {
  if (mode === 'visitor') return target ? `${target}-visit` : 'visitor'
  const known: Record<string, string> = { '22': 'ssh', '3389': 'rdp', '5900': 'vnc', '80': 'web', '3000': 'web', '8080': 'web' }
  const base = known[port] || (port ? `${type}-${port}` : type)
  return mode === 'p2p' ? `${base}-p2p` : base
}

function TunnelEditor({ initial, ov, onClose, onSaved }: { initial: Partial<FrpProxy>; ov: Overview; onClose: () => void; onSaved: () => void }) {
  const { notify } = useShell()
  const isNew = !initial.id
  const initialTarget = initial.target_id ? ov.proxies.find((p) => p.id === initial.target_id) : undefined
  // A new visitor opened from a P2P tunnel's menu starts on another client of the same server.
  const firstVisitorClient =
    initial.type === 'visitor' && !initial.client_id && initialTarget
      ? ov.clients.find((c) => c.id !== initialTarget.client_id && c.server_id === ov.clients.find((x) => x.id === initialTarget.client_id)?.server_id)?.id
      : undefined
  const [mode, setMode] = useState<EditorMode>(modeOf(initial.type))
  const startClient = initial.client_id || firstVisitorClient || ov.clients[0]?.id || ''
  // Where the tunnel lives: "c:<client>" for a machine with frpc, "local" / "h:<host>" for one
  // that gets frpc installed on save.
  const [machine, setMachine] = useState(startClient ? `c:${startClient}` : ov.local_unsupported ? '' : 'local')
  const [hosts, setHosts] = useState<Host[]>([])
  const [serverId, setServerId] = useState(ov.servers[0]?.id || '')
  const [step, setStep] = useState('')
  const [installedClient, setInstalledClient] = useState('')
  const [installFailedHost, setInstallFailedHost] = useState('')
  const [probe, setProbe] = useState<(ProbeResult & { key: string }) | null>(null)
  const [f, setF] = useState({
    client_id: startClient,
    name: initial.name || (initialTarget ? `${initialTarget.name}-visit` : ''),
    p2p: (initial.type === 'stcp' ? 'stcp' : 'xtcp') as 'xtcp' | 'stcp',
    local_ip: initial.local_ip || '127.0.0.1',
    local_port: initial.local_port ? String(initial.local_port) : '',
    remote_port: initial.remote_port ? String(initial.remote_port) : '',
    subdomain: initial.subdomain || '',
    secret_key: '',
    target_id: initial.target_id || '',
    bind_port: initial.bind_port ? String(initial.bind_port) : '',
    enabled: initial.enabled ?? true,
  })
  const [preset, setPreset] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [shownKey, setShownKey] = useState('')
  const client = ov.clients.find((c) => c.id === f.client_id)
  const newMachine = !client && machine !== ''
  const srv = ov.servers.find((s) => s.id === (client ? client.server_id : serverId))
  const freeHosts = hosts.filter((h) => !ov.clients.some((c) => c.host_id === h.id))
  const whereLabel = client ? clientLabel(client) : machine === 'local' ? '本机' : hosts.find((h) => `h:${h.id}` === machine)?.name || '这台机器'
  useEffect(() => {
    if (!isNew) return
    api<Host[]>('/api/hosts')
      .then(setHosts)
      .catch(() => setHosts([]))
  }, [isNew])
  const probeKey = `${machine}|${f.local_ip}|${f.local_port}`
  useEffect(() => {
    const port = Number(f.local_port)
    if (!machine || mode === 'visitor' || mode === 'udp' || !Number.isInteger(port) || port <= 0 || port > 65535) {
      setProbe(null)
      return
    }
    const where = machine.startsWith('c:') ? { client_id: machine.slice(2) } : machine === 'local' ? { local: true } : { host_id: machine.slice(2) }
    const key = probeKey
    const t = window.setTimeout(() => {
      api<ProbeResult>('/api/frp/probe', { method: 'POST', body: JSON.stringify({ ...where, ip: f.local_ip, port }) })
        .then((r) => setProbe({ ...r, key }))
        .catch(() => setProbe(null))
    }, 600)
    return () => window.clearTimeout(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [probeKey, mode])
  const pickMachine = (v: string) => {
    setMachine(v)
    setInstallFailedHost('')
    set('client_id', v.startsWith('c:') ? v.slice(2) : '')
  }
  const set = <K extends keyof typeof f>(k: K, v: (typeof f)[K]) => {
    setF((x) => ({ ...x, [k]: v }))
    setErr('')
  }
  const type: FrpProxy['type'] = mode === 'p2p' ? f.p2p : mode
  const remotePlaceholder = String(suggestPort(ov, srv, type, initial.id))
  const bindPlaceholder = String(suggestBindPort(ov, f.client_id, initial.id))
  // P2P tunnels a visitor on this client can open: other clients on the same server.
  const targets = ov.proxies.filter((p) => {
    if (!isP2P(p.type)) return false
    const owner = ov.clients.find((c) => c.id === p.client_id)
    return owner && owner.id !== f.client_id && owner.server_id === srv?.id
  })
  const target = ov.proxies.find((p) => p.id === f.target_id)
  const targetClient = target && ov.clients.find((c) => c.id === target.client_id)

  const applyPreset = (p: Preset) => {
    setPreset(p.key)
    setErr('')
    if (p.mode === 'http' && !srv?.subdomain_host) {
      setMode('tcp')
      setF((x) => ({ ...x, name: x.name || p.name, local_port: String(p.port) }))
      return
    }
    setMode(p.mode)
    setF((x) => ({
      ...x,
      name: p.name || x.name,
      local_port: p.port ? String(p.port) : x.local_port,
      p2p: p.p2p || x.p2p,
      subdomain: p.mode === 'http' && !x.subdomain ? p.name : x.subdomain,
    }))
  }

  const revealKey = async () => {
    try {
      setShownKey((await api<{ secret_key: string }>(`/api/frp/proxies/${initial.id}/secret`)).secret_key)
    } catch (e: any) {
      setErr(e.message)
    }
  }

  /** The client to save the tunnel on, installing frpc on the chosen machine first if needed. */
  const ensureClient = async (): Promise<string> => {
    if (client) return client.id
    if (installedClient) return installedClient
    const hostId = machine.startsWith('h:') ? machine.slice(2) : ''
    if (machine === 'local') {
      setStep('正在本机安装 frpc（首次需要下载 frp，可能要一点时间）…')
      await api('/api/frp/clients/local', {
        method: 'POST',
        body: JSON.stringify({ server_id: serverId, name: 'local', admin_port: 7400, version: 'latest', bin_path: '' }),
      })
    } else {
      setStep(`正在为 ${whereLabel} 安装 frpc…`)
      let task = await api<InitTask>(`/api/hosts/${hostId}/frpc`, { method: 'POST', body: JSON.stringify({ server_id: serverId }) })
      while (task.status === 'running') {
        await new Promise((r) => window.setTimeout(r, 1500))
        task = await api<InitTask>(`/api/init-tasks/${task.id}`)
        const last = task.logs?.[task.logs.length - 1]?.message
        if (last) setStep(`安装 frpc：${last}`)
      }
      if (task.status !== 'success') {
        setInstallFailedHost(hostId)
        throw new Error(`frpc 安装失败：${task.error || task.status}`)
      }
    }
    const fresh = await api<Overview>('/api/frp/overview')
    const c = fresh.clients.find((x) => (machine === 'local' ? x.local : x.host_id === hostId))
    if (!c) throw new Error('frpc 已安装，但没有找到它的客户端记录，请到「客户端」页查看')
    setInstalledClient(c.id)
    return c.id
  }

  const save = async () => {
    setErr('')
    // Checked before anything is installed: a bad name must not leave a half-done setup behind.
    let name = f.name.trim()
    if (!name) {
      name = defaultTunnelName(mode, type, f.local_port, target?.name)
      setF((x) => ({ ...x, name }))
    }
    if (!/^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$/.test(name)) {
      setErr(`隧道名称「${name}」只能用英文字母、数字、_ 和 -，且以字母或数字开头（不能有中文、空格或点）`)
      return
    }
    setBusy(true)
    let clientId = ''
    try {
      clientId = await ensureClient()
    } catch (e: any) {
      setErr(e.message)
      setBusy(false)
      setStep('')
      return
    }
    setStep('')
    const body = {
      client_id: clientId,
      name,
      type,
      enabled: f.enabled,
      local_ip: f.local_ip,
      local_port: mode === 'visitor' ? 0 : Number(f.local_port) || 0,
      remote_port: mode === 'tcp' || mode === 'udp' ? Number(f.remote_port || remotePlaceholder) || 0 : 0,
      subdomain: mode === 'http' ? f.subdomain : '',
      secret_key: mode === 'p2p' ? f.secret_key : '',
      target_id: mode === 'visitor' ? f.target_id : '',
      bind_port: mode === 'visitor' ? Number(f.bind_port || bindPlaceholder) || 0 : 0,
    }
    try {
      const r = await api<{ note?: string; warning?: string }>(isNew ? '/api/frp/proxies' : `/api/frp/proxies/${initial.id}`, {
        method: isNew ? 'POST' : 'PUT',
        body: JSON.stringify(body),
      })
      notify(r.warning || r.note || (!client ? '已安装客户端并创建隧道' : '已保存'), Boolean(r.warning))
      onSaved()
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  const localFields = (
    <div className="grid grid-cols-3 gap-3">
      <div className="col-span-2">
        <label className="ui-label">本地地址</label>
        <input className="ui-input font-mono" value={f.local_ip} onChange={(e) => set('local_ip', e.target.value)} />
        <div className="mt-1 text-[12px] text-muted">从{client ? <ClientName c={client} /> : whereLabel}上看的地址，也可以是它能访问的局域网设备</div>
      </div>
      <div>
        <label className="ui-label">本地端口</label>
        <input className="ui-input font-mono" value={f.local_port} onChange={(e) => set('local_port', e.target.value)} placeholder="22" />
      </div>
      {probe && probe.key === probeKey && (
        <div className="col-span-3">
          {probe.ok ? (
            <div className="text-[12px] text-tone-ok">
              ✓ {whereLabel}上 {f.local_ip}:{f.local_port} 有服务在监听
            </div>
          ) : probe.unknown ? (
            <div className="text-[12px] text-muted">未能检查本地服务：{probe.error}</div>
          ) : (
            <Notice tone="warn">
              {whereLabel}上 {f.local_ip}:{f.local_port} {probe.error}。{probe.hint}。隧道仍可保存，但外部连进来会立即断开。
            </Notice>
          )}
        </div>
      )}
    </div>
  )

  return (
    <Modal title={isNew ? '新建隧道' : `编辑隧道 ${initial.name}`} onClose={busy ? () => {} : onClose} wide>
      <fieldset disabled={busy} className="space-y-3">
        {isNew && (
          <div>
            <label className="ui-label">常用模板</label>
            <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
              {PRESETS.map((p) => (
                <button
                  key={p.key}
                  type="button"
                  onClick={() => applyPreset(p)}
                  className={`rounded-lg border px-2.5 py-2 text-left transition-colors ${
                    preset === p.key ? 'border-tone-info bg-tone-info-soft' : 'border-hairline hover:bg-surface-strong'
                  }`}
                >
                  <div className="text-[13px] font-medium text-ink">{p.label}</div>
                  <div className="mt-0.5 text-[11px] leading-snug text-muted">{p.hint}</div>
                </button>
              ))}
            </div>
          </div>
        )}
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label className="ui-label">{mode === 'visitor' ? '访问端（在哪台机器上使用）' : '所在机器（要开放端口的那台）'}</label>
            <select className="ui-input" value={machine} disabled={!isNew} onChange={(e) => pickMachine(e.target.value)}>
              {machine === '' && <option value="">选择机器…</option>}
              <optgroup label="已装客户端">
                {ov.clients.map((c) => (
                  <option key={c.id} value={`c:${c.id}`}>
                    {clientLabel(c)}
                  </option>
                ))}
              </optgroup>
              {isNew && (
                <optgroup label="未装客户端（保存时自动安装 frpc）">
                  {!ov.clients.some((c) => c.local) && !ov.local_unsupported && <option value="local">本机</option>}
                  {freeHosts.map((h) => (
                    <option key={h.id} value={`h:${h.id}`}>
                      {h.name}（{h.host}）
                    </option>
                  ))}
                </optgroup>
              )}
            </select>
          </div>
          <div>
            <label className="ui-label">名称</label>
            <input className="ui-input font-mono" value={f.name} onChange={(e) => set('name', e.target.value)} placeholder={`留空自动命名：${defaultTunnelName(mode, type, f.local_port, target?.name)}`} />
            <div className="mt-1 text-[12px] text-muted">英文字母、数字、_ 和 -，同一客户端内不能重复</div>
          </div>
        </div>
        {newMachine && (
          <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
            <div className="text-[12px] text-body">
              {whereLabel}还没有安装客户端（frpc）。客户端是运行在这台机器上、负责连接服务端的程序，一台机器装一次即可；保存时会自动安装，之后这台机器的所有隧道都通过它转发。
            </div>
            <div>
              <label className="ui-label">连接到服务端</label>
              <select className="ui-input" value={serverId} onChange={(e) => setServerId(e.target.value)}>
                {ov.servers.map((s) => (
                  <option key={s.id} value={s.id}>
                    {serverLabel(s)} · {s.addr}:{s.bind_port}
                  </option>
                ))}
              </select>
            </div>
          </div>
        )}
        <div>
          <label className="ui-label">类型</label>
          <Segmented
            value={mode}
            onChange={(v) => {
              if (!isNew && (v === 'visitor') !== (mode === 'visitor')) return
              setMode(v)
              setErr('')
            }}
            options={[
              { value: 'tcp', label: 'TCP' },
              { value: 'udp', label: 'UDP' },
              { value: 'http', label: 'HTTP(S) 子域名' },
              { value: 'p2p', label: '点对点 P2P' },
              { value: 'visitor', label: 'P2P 访问端' },
            ]}
          />
        </div>

        {mode === 'visitor' ? (
          <>
            <Notice tone="info">
              访问端运行在{client ? <ClientName c={client} /> : '这台机器'}上：在本机监听一个端口，连接它就等于连接对方机器的服务；数据不经公网端口暴露。
            </Notice>
            <div>
              <label className="ui-label">要访问的点对点隧道</label>
              {targets.length === 0 ? (
                <Notice tone="warn">同一服务端下的其他客户端还没有点对点隧道。先在要被访问的机器上新建一条「点对点 P2P」隧道。</Notice>
              ) : (
                <select
                  className="ui-input"
                  value={f.target_id}
                  onChange={(e) => {
                    const t = ov.proxies.find((p) => p.id === e.target.value)
                    setF((x) => ({ ...x, target_id: e.target.value, name: x.name || (t ? `${t.name}-visit` : '') }))
                    setErr('')
                  }}
                >
                  <option value="">选择隧道…</option>
                  {targets.map((t) => {
                    const owner = ov.clients.find((c) => c.id === t.client_id)
                    return (
                      <option key={t.id} value={t.id}>
                        {owner ? clientLabel(owner) : '?'} · {t.name}（{t.local_ip}:{t.local_port}，{TYPE_LABEL[t.type]}）
                      </option>
                    )
                  })}
                </select>
              )}
            </div>
            <div className="grid grid-cols-3 gap-3">
              <div className="col-span-2">
                <label className="ui-label">本地监听地址</label>
                <input className="ui-input font-mono" value={f.local_ip} onChange={(e) => set('local_ip', e.target.value)} />
                <div className="mt-1 text-[12px] text-muted">127.0.0.1 只供本机使用；0.0.0.0 让局域网其他设备也能用</div>
              </div>
              <div>
                <label className="ui-label">本地监听端口</label>
                <input className="ui-input font-mono" value={f.bind_port} onChange={(e) => set('bind_port', e.target.value)} placeholder={bindPlaceholder} />
              </div>
            </div>
            {target && (
              <div className="rounded-lg bg-surface p-3 text-[12px] leading-relaxed text-body">
                在{client ? <ClientName c={client} /> : '访问端'}上连接{' '}
                <code className="font-mono">
                  {f.local_ip === '0.0.0.0' ? '127.0.0.1' : f.local_ip}:{f.bind_port || bindPlaceholder}
                </code>
                ，即访问{targetClient ? <ClientName c={targetClient} /> : '对方'}的{' '}
                <code className="font-mono">
                  {target.local_ip}:{target.local_port}
                </code>
                {target.local_port === 22 && (
                  <>
                    ，例如 <code className="font-mono">ssh -p {f.bind_port || bindPlaceholder} 用户名@127.0.0.1</code>
                  </>
                )}
                。
              </div>
            )}
          </>
        ) : (
          localFields
        )}

        {mode === 'http' &&
          (srv?.subdomain_host ? (
            <div>
              <label className="ui-label">子域名</label>
              <div className="flex items-center gap-1.5">
                <input className="ui-input font-mono" value={f.subdomain} onChange={(e) => set('subdomain', e.target.value.toLowerCase())} placeholder="demo" />
                <span className="shrink-0 font-mono text-muted">.{srv.subdomain_host}</span>
              </div>
              <div className="mt-1 text-[12px] text-muted">通过 https://{f.subdomain || 'demo'}.{srv.subdomain_host} 访问，证书由服务端的 Caddy 自动申请，通常几十秒内生效。</div>
            </div>
          ) : (
            <Notice tone="warn">该客户端连接的服务端未配置 HTTP 子域名根域。请在「服务端 · 配置」中填写子域名根域，或改用 TCP。</Notice>
          ))}

        {(mode === 'tcp' || mode === 'udp') && (
          <div>
            <label className="ui-label">远程端口</label>
            <input className="ui-input font-mono" value={f.remote_port} onChange={(e) => set('remote_port', e.target.value)} placeholder={remotePlaceholder} />
            <div className="mt-1 text-[12px] text-muted">
              访问地址：{srv?.addr || '服务端'}:{f.remote_port || remotePlaceholder}
              {srv?.allow_ports && `（服务端允许 ${srv.allow_ports}）`}
            </div>
          </div>
        )}

        {mode === 'p2p' && (
          <>
            <div>
              <label className="ui-label">连接方式</label>
              <Segmented
                value={f.p2p}
                onChange={(v) => set('p2p', v)}
                options={[
                  { value: 'xtcp', label: '直连（xtcp）' },
                  { value: 'stcp', label: '经服务器中转（stcp）' },
                ]}
              />
              <div className="mt-1 text-[12px] text-muted">
                {f.p2p === 'xtcp'
                  ? '两端尝试打洞直连，速度快、不占服务器带宽；部分网络（对称 NAT、公司网络）下可能连不上，这时改用中转。'
                  : '流量经 frps 转发，任何网络下都能连；速度受服务器带宽限制。'}
                两种方式都不在服务端开放公网端口。
              </div>
            </div>
            <div>
              <label className="ui-label">访问密钥</label>
              <div className="flex items-center gap-2">
                <input
                  className="ui-input font-mono"
                  value={f.secret_key}
                  onChange={(e) => set('secret_key', e.target.value)}
                  placeholder={isNew ? '留空自动生成' : '留空保持不变'}
                />
                {!isNew && (
                  <button type="button" className="ui-btn shrink-0" onClick={revealKey}>
                    显示当前密钥
                  </button>
                )}
              </div>
              {shownKey && <div className="mt-1 font-mono text-[12px] text-body">{shownKey}</div>}
              <div className="mt-1 text-[12px] text-muted">
                Dashbord 管理的访问端会自动使用这个密钥；修改后会同步更新所有访问端。保存后在隧道菜单中选择「添加访问端」，在要访问它的机器上使用。
              </div>
            </div>
          </>
        )}

        <label className="flex items-center gap-2 text-body">
          <input type="checkbox" checked={f.enabled} onChange={(e) => set('enabled', e.target.checked)} /> 启用
        </label>
        {(mode === 'tcp' || mode === 'udp') && (f.local_port === '22' || f.local_port === '3389' || f.local_port === '5900') && (
          <Notice tone="warn">该端口会直接暴露在公网上，请确认已关闭密码登录或使用强密码；只给自己的设备用时，更推荐「点对点 P2P」或 Tailscale。</Notice>
        )}
        {err && (
          <div className="whitespace-pre-wrap text-tone-error">
            {err}
            {installFailedHost && (
              <button
                type="button"
                className="ml-2 text-tone-info hover:underline"
                onClick={() => {
                  onClose()
                  openDeployHost({ kind: 'frp', mode: 'frpc', hostId: installFailedHost, from: { module: 'tailscale', tab: 'frp-tunnels' } })
                }}
              >
                在「部署 · 机器」中查看详情 / 处理已有 frpc
              </button>
            )}
          </div>
        )}
      </fieldset>
      {step && (
        <div className="mt-3 flex items-center gap-2 truncate text-[12px] text-muted">
          <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin" /> <span className="truncate">{step}</span>
        </div>
      )}
      <div className="mt-4 flex justify-end">
        <button
          className="ui-btn ui-btn-primary"
          disabled={busy || !machine || (newMachine && !serverId) || (mode === 'visitor' && !f.target_id)}
          onClick={save}
        >
          {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} {newMachine && !installedClient ? '安装客户端并创建隧道' : isNew ? '创建并生效' : '保存并生效'}
        </button>
      </div>
    </Modal>
  )
}
