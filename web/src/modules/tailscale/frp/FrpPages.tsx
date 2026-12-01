import { useCallback, useEffect, useMemo, useState } from 'react'
import { Cable, ExternalLink, FileCode2, FileInput, Gauge, Globe, Settings2, ShieldCheck, Laptop, Loader2, Pencil, Play, Plus, RefreshCw, RotateCw, Server, Square, SquarePen, Trash2, Upload, X } from 'lucide-react'
import { api, formatBytes } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import { useShell } from '../../../shell/context'
import { openDeployHost } from '../../../shell/live'
import type { Host } from '../../../types'
import { ServerConfigViewer, ServerSettingsModal } from './ServerSettings'
import { ClientExtraEditor, LocalImportModal, type LocalDetection } from './LocalImport'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, RowMenu, Segmented, StatGrid, StatTile, Tag, type Tone } from '../../../ui/kit'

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
  type: 'tcp' | 'udp' | 'http'
  local_ip: string
  local_port: number
  remote_port: number
  subdomain: string
  enabled: boolean
}

interface Overview {
  servers: FrpServer[]
  clients: FrpClient[]
  proxies: FrpProxy[]
  local_unsupported: string
}

interface ServerLive {
  info?: { version: string; totalTrafficIn: number; totalTrafficOut: number; curConns: number; clientCounts: number }
  proxies?: { name: string; type: string; status: string; todayTrafficIn: number; todayTrafficOut: number; curConns: number }[]
  error?: string
}

interface ClientLive {
  state: 'running' | 'stopped' | 'failed' | 'not_installed' | 'unknown'
  proxies?: { name: string; type: string; status: string; err: string; remote_addr: string }[]
  error?: string
}

const CLIENT_STATE: Record<ClientLive['state'], { label: string; tone: Tone }> = {
  running: { label: '运行中', tone: 'ok' },
  stopped: { label: '已停止', tone: 'neutral' },
  failed: { label: '失败', tone: 'error' },
  not_installed: { label: '未安装', tone: 'warn' },
  unknown: { label: '未知', tone: 'neutral' },
}

const clientLabel = (c: FrpClient) => (c.local ? '本机' : c.host_name || c.name)

/** How a server is shown: the host it runs on, or its address for an external one. */
export const serverLabel = (s: FrpServer) => (s.external ? `外部 ${s.addr}` : s.host_name || '（机器已删除）')

/** The address visitors use for a tunnel. */
export function publicAddr(p: FrpProxy, srv?: FrpServer): string {
  if (!srv) return ''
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
    refreshLive(ov, what)
    const t = setInterval(() => refreshLive(ov, what), 20000)
    return () => clearInterval(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, key, what])
}

// ---------- shared bits ----------

export function Modal({ title, onClose, children, wide }: { title: string; onClose: () => void; children: React.ReactNode; wide?: boolean }) {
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

/** Picks a managed Linux host, then opens the deploy module's frps / frpc install dialog. */
function HostPicker({ mode, exclude, onClose }: { mode: 'frps' | 'frpc'; exclude: Set<string>; onClose: () => void }) {
  const [hosts, setHosts] = useState<Host[] | null>(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    api<Host[]>('/api/hosts')
      .then((hs) => setHosts(hs.filter((h) => h.os_family !== 'darwin')))
      .catch((e) => setErr(e.message))
  }, [])
  const pick = (h: Host) => {
    onClose()
    openDeployHost({ kind: 'frp', mode, hostId: h.id })
  }
  return (
    <Modal title={mode === 'frps' ? '选择安装 frps 的机器' : '选择安装 frpc 的机器'} onClose={onClose}>
      <p className="mb-3 text-muted">
        {mode === 'frps' ? '服务端需要公网 IP（或可从公网访问的端口）。' : '机器能通过 SSH 连上即可，无需公网 IP（例如家里 NAS、内网服务器）。'}
        列表来自「部署 · 机器」，仅支持 Linux。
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
          <button
            key={h.id}
            onClick={() => pick(h)}
            className="flex w-full items-center justify-between rounded-lg border border-hairline-soft px-3 py-2 text-left hover:bg-surface"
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
    svc.startsWith('docker:') ? `容器 ${svc.slice(7)}` : svc.startsWith('systemd:') ? svc.slice(8) : svc === 'process' ? '独立进程' : svc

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
          description="frp 和 Tailscale 互补：Tailscale 让你自己的设备互相访问（访问端也要装客户端），frp 把某个端口直接暴露到公网，适合给别人看 demo、接收 webhook、对外开放 NAS 等。先在一台有公网 IP 的机器上安装 frps。"
          action={
            <button className="ui-btn ui-btn-primary" onClick={() => setPicker(true)}>
              <Plus className="h-3.5 w-3.5" /> 安装 frps
            </button>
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
                    {s.external ? '外部服务端' : s.host_name || '（机器已删除）'}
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
                      { label: '修改客户端连接地址', icon: Pencil, onClick: () => setEditAddr(s) },
                      ...(!s.managed && !s.dashboard_port ? [{ label: '开启管理 API', icon: Gauge, onClick: () => enableAPI(s) }] : []),
                      s.managed
                        ? { label: '重新安装 / 升级', icon: RotateCw, onClick: () => openDeployHost({ kind: 'frp', mode: 'frps', hostId: s.host_id }) }
                        : { label: '转为 Dashbord 管理', icon: ShieldCheck, onClick: () => openDeployHost({ kind: 'frp', mode: 'frps', hostId: s.host_id }) },
                      { label: s.managed ? '删除' : '删除记录', icon: Trash2, danger: true, separator: true, onClick: () => remove(s) },
                          ]
                    }
                  />
                }
              >
                {s.external ? (
                  <Notice tone="info">
                    外部服务端：Dashbord 只记录地址、端口和 Token，用来生成客户端配置；不显示在线状态。若它在你的某台机器上，可以在「部署」中添加这台机器，再在服务端页接管它。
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
                )}
              </Card>
            )
          })}
        </div>
      )}
      {picker && <HostPicker mode="frps" exclude={new Set(ov.servers.filter((s) => !s.external).map((s) => s.host_id))} onClose={() => setPicker(false)} />}
      {editAddr && <AddrEditor server={editAddr} onClose={() => setEditAddr(null)} onSaved={data.refresh} />}
      {settings && <ServerSettingsModal server={settings} onClose={() => setSettings(null)} onSaved={data.refresh} />}
      {viewConfig && <ServerConfigViewer server={viewConfig} onClose={() => setViewConfig(null)} />}
    </Page>
  )
}

function AddrEditor({ server, onClose, onSaved }: { server: FrpServer; onClose: () => void; onSaved: () => void }) {
  const { notify } = useShell()
  const [addr, setAddr] = useState(server.addr)
  const [port, setPort] = useState(String(server.bind_port))
  const [token, setToken] = useState('')
  const [sub, setSub] = useState(server.subdomain_host)
  const [busy, setBusy] = useState(false)
  const save = async () => {
    setBusy(true)
    try {
      const body = server.external ? { addr, bind_port: Number(port) || 0, token, subdomain_host: sub } : { addr }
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
    <Modal title={server.external ? '修改外部服务端连接信息' : '修改客户端连接地址'} onClose={onClose}>
      <div className="space-y-3">
        <div className="grid grid-cols-3 gap-3">
          <div className={server.external ? 'col-span-2' : 'col-span-3'}>
            <label className="ui-label">地址（IP 或域名）</label>
            <input className="ui-input font-mono" value={addr} onChange={(e) => setAddr(e.target.value)} />
          </div>
          {server.external && (
            <div>
              <label className="ui-label">端口</label>
              <input className="ui-input font-mono" value={port} onChange={(e) => setPort(e.target.value)} />
            </div>
          )}
        </div>
        {server.external && (
          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="ui-label">Token</label>
              <input className="ui-input font-mono" type="password" autoComplete="new-password" value={token} onChange={(e) => setToken(e.target.value)} placeholder="留空不修改" />
            </div>
            <div>
              <label className="ui-label">子域名根域（可选）</label>
              <input className="ui-input font-mono" value={sub} onChange={(e) => setSub(e.target.value)} placeholder="服务端的 subDomainHost" />
            </div>
          </div>
        )}
      </div>
      <p className="mt-2 text-muted">
        {server.external ? '这里只修改 Dashbord 的记录（服务端本身不受影响），' : ''}保存后会向连接到该服务端的 Dashbord 客户端重新下发配置。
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
  const [extraOf, setExtraOf] = useState<FrpClient | null>(null)
  const [config, setConfig] = useState<{ title: string; path: string; config: string } | null>(null)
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
      setConfig({ title: `frpc 配置 · ${clientLabel(c)}`, ...r })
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
        description="运行 frpc 的机器：本机以用户服务运行（无需 root，在「本机服务」中也能看到），远程机器以 systemd 服务运行。"
        actions={
          <>
            <button className="ui-btn" onClick={() => data.refreshLive(ov, 'clients')}>
              <RefreshCw className="h-3.5 w-3.5" /> 刷新
            </button>
            <button className="ui-btn" disabled={ov.servers.length === 0} onClick={() => setPicker(true)}>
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
              disabled={ov.servers.length === 0 || Boolean(ov.local_unsupported)}
              title={ov.local_unsupported || undefined}
              onClick={() => setLocalForm(true)}
            >
              <Laptop className="h-3.5 w-3.5" /> {hasLocal ? '重装本机 frpc' : '本机安装 frpc'}
            </button>
          </>
        }
      />
      {ov.servers.length === 0 && <Notice tone="info">请先在「服务端」页安装或接管一个 frps；如果本机已经在用 frpc，也可以直接「导入本机已有 frpc」。</Notice>}
      {ov.clients.length === 0 ? (
        ov.servers.length > 0 && (
          <EmptyState icon={Laptop} title="还没有客户端" description="在本机或远程机器上安装 frpc（或导入本机已有的 frpc）后，就可以在「隧道」页添加端口映射。" />
        )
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
                const total = ov.proxies.filter((p) => p.client_id === c.id && p.enabled).length
                const running = live?.proxies?.filter((p) => p.status === 'running').length ?? 0
                const isRunning = live?.state === 'running'
                return (
                  <tr key={c.id}>
                    <td>
                      <div className="flex items-center gap-2">
                        {c.local ? <Laptop className="h-4 w-4 text-muted" /> : <Server className="h-4 w-4 text-muted" />}
                        <span className="font-medium text-ink">{clientLabel(c)}</span>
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
                      {c.server_name || c.server_addr}
                      {c.server_name && <span className="ml-1">({c.server_addr})</span>}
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
                            { label: '重启', icon: RotateCw, onClick: () => control(c, 'restart') },
                            {
                              label: '重新推送配置',
                              icon: Upload,
                              onClick: () => act(c, 'apply', () => api(`/api/frp/clients/${c.id}/apply`, { method: 'POST' })),
                            },
                            { label: '查看 frpc.toml', icon: FileCode2, onClick: () => showConfig(c) },
                            { label: '附加配置（原样保留）', icon: SquarePen, onClick: () => setExtraOf(c) },
                            ...(c.local
                              ? []
                              : [{ label: '重新安装', icon: RotateCw, onClick: () => openDeployHost({ kind: 'frp', mode: 'frpc', hostId: c.host_id }) }]),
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
      {extraOf && <ClientExtraEditor client={extraOf} label={clientLabel(extraOf)} onClose={() => setExtraOf(null)} onSaved={data.refresh} />}
      {config && (
        <Modal title={config.title} onClose={() => setConfig(null)} wide>
          <div className="mb-2 font-mono text-muted">{config.path}</div>
          <pre className="overflow-auto rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[12px] leading-relaxed text-body">{config.config}</pre>
          <p className="mt-2 text-muted">该文件由 Dashbord 生成，隧道请在「隧道」页修改，其余原样保留的部分在客户端菜单「附加配置」中修改；Token 与密码已隐藏。</p>
        </Modal>
      )}
    </Page>
  )
}

function LocalInstall({ servers, current, onClose, onDone }: { servers: FrpServer[]; current?: FrpClient; onClose: () => void; onDone: () => void }) {
  const { notify } = useShell()
  const [serverId, setServerId] = useState(current?.server_id || servers[0]?.id || '')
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
  const install = async () => {
    setBusy(true)
    setErr('')
    setLog([bin ? '正在安装...' : '正在安装，下载 frp 可能需要一点时间...'])
    try {
      const r = await api<{ log: string[] }>('/api/frp/clients/local', {
        method: 'POST',
        body: JSON.stringify({ server_id: serverId, name, admin_port: Number(adminPort) || 7400, version, bin_path: bin.trim() }),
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
        <div>
          <label className="ui-label">连接到服务端</label>
          <select className="ui-input" value={serverId} onChange={(e) => setServerId(e.target.value)}>
            {servers.map((s) => (
              <option key={s.id} value={s.id}>
                {serverLabel(s)} · {s.addr}:{s.bind_port}
              </option>
            ))}
          </select>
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
          <button className="ui-btn ui-btn-primary" disabled={busy || !serverId} onClick={install}>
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
    if (!s) return { label: '未加载', tone: 'warn' as Tone, title: '客户端尚未加载这条隧道，可在客户端页「重新推送配置」' }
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
      description: `${publicAddr(p, serverOf[p.client_id]) || p.name} 将立即停止对外提供访问。`,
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
        description="把客户端所在机器的端口映射到服务端。保存后自动写入 frpc.toml 并热加载；失败会自动还原。"
        actions={
          <button className="ui-btn ui-btn-primary" disabled={ov.clients.length === 0} onClick={() => setEditing({ client_id: ov.clients[0]?.id, type: 'tcp', enabled: true })}>
            <Plus className="h-3.5 w-3.5" /> 新建隧道
          </button>
        }
      />
      {ov.clients.length === 0 ? (
        <EmptyState icon={Cable} title="还没有客户端" description="先在「客户端」页为本机或远程机器安装 frpc。" />
      ) : ov.proxies.length === 0 ? (
        <EmptyState
          icon={Cable}
          title="还没有隧道"
          description="例如：TCP 隧道把本机 22 端口映射为 服务端:6022；HTTP 隧道把本机 3000 端口发布为 https://demo.你的域名。"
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
                        <Tag mono>{p.type.toUpperCase()}</Tag>
                      </div>
                    </td>
                    <td className="text-muted">{c ? clientLabel(c) : '—'}</td>
                    <td className="font-mono text-[12px]">
                      {p.local_ip}:{p.local_port}
                    </td>
                    <td className="font-mono text-[12px]">
                      {p.type === 'http' && addr ? (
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

function TunnelEditor({ initial, ov, onClose, onSaved }: { initial: Partial<FrpProxy>; ov: Overview; onClose: () => void; onSaved: () => void }) {
  const { notify } = useShell()
  const isNew = !initial.id
  const [f, setF] = useState({
    client_id: initial.client_id || ov.clients[0]?.id || '',
    name: initial.name || '',
    type: (initial.type || 'tcp') as FrpProxy['type'],
    local_ip: initial.local_ip || '127.0.0.1',
    local_port: initial.local_port ? String(initial.local_port) : '',
    remote_port: initial.remote_port ? String(initial.remote_port) : '',
    subdomain: initial.subdomain || '',
    enabled: initial.enabled ?? true,
  })
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const client = ov.clients.find((c) => c.id === f.client_id)
  const srv = ov.servers.find((s) => s.id === client?.server_id)
  const set = <K extends keyof typeof f>(k: K, v: (typeof f)[K]) => {
    setF((x) => ({ ...x, [k]: v }))
    setErr('')
  }
  const remotePlaceholder = String(suggestPort(ov, srv, f.type, initial.id))

  const save = async () => {
    setBusy(true)
    setErr('')
    const body = {
      ...f,
      local_port: Number(f.local_port) || 0,
      remote_port: f.type === 'http' ? 0 : Number(f.remote_port || remotePlaceholder) || 0,
    }
    try {
      const r = await api<{ note?: string; warning?: string }>(isNew ? '/api/frp/proxies' : `/api/frp/proxies/${initial.id}`, {
        method: isNew ? 'POST' : 'PUT',
        body: JSON.stringify(body),
      })
      notify(r.warning || r.note || '已保存', Boolean(r.warning))
      onSaved()
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal title={isNew ? '新建隧道' : `编辑隧道 ${initial.name}`} onClose={busy ? () => {} : onClose}>
      <fieldset disabled={busy} className="space-y-3">
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label className="ui-label">客户端</label>
            <select className="ui-input" value={f.client_id} disabled={!isNew} onChange={(e) => set('client_id', e.target.value)}>
              {ov.clients.map((c) => (
                <option key={c.id} value={c.id}>
                  {clientLabel(c)}
                </option>
              ))}
            </select>
          </div>
          <div>
            <label className="ui-label">名称</label>
            <input className="ui-input font-mono" value={f.name} onChange={(e) => set('name', e.target.value)} placeholder="ssh / web / nas" />
          </div>
        </div>
        <div>
          <label className="ui-label">类型</label>
          <Segmented
            value={f.type}
            onChange={(v) => set('type', v)}
            options={[
              { value: 'tcp', label: 'TCP' },
              { value: 'udp', label: 'UDP' },
              { value: 'http', label: 'HTTP(S) 子域名' },
            ]}
          />
        </div>
        <div className="grid grid-cols-3 gap-3">
          <div className="col-span-2">
            <label className="ui-label">本地地址</label>
            <input className="ui-input font-mono" value={f.local_ip} onChange={(e) => set('local_ip', e.target.value)} />
            <div className="mt-1 text-[12px] text-muted">从{client ? clientLabel(client) : '客户端'}上看的地址，也可以是它能访问的局域网设备</div>
          </div>
          <div>
            <label className="ui-label">本地端口</label>
            <input className="ui-input font-mono" value={f.local_port} onChange={(e) => set('local_port', e.target.value)} placeholder="22" />
          </div>
        </div>
        {f.type === 'http' ? (
          srv?.subdomain_host ? (
            <div>
              <label className="ui-label">子域名</label>
              <div className="flex items-center gap-1.5">
                <input className="ui-input font-mono" value={f.subdomain} onChange={(e) => set('subdomain', e.target.value.toLowerCase())} placeholder="demo" />
                <span className="shrink-0 font-mono text-muted">.{srv.subdomain_host}</span>
              </div>
              <div className="mt-1 text-[12px] text-muted">通过 https://{f.subdomain || 'demo'}.{srv.subdomain_host} 访问，证书由服务端的 Caddy 自动申请，通常几十秒内生效。</div>
            </div>
          ) : (
            <Notice tone="warn">该客户端连接的服务端未配置 HTTP 子域名根域。请在「服务端」页重新安装 frps 并填写子域名根域，或改用 TCP。</Notice>
          )
        ) : (
          <div>
            <label className="ui-label">远程端口</label>
            <input className="ui-input font-mono" value={f.remote_port} onChange={(e) => set('remote_port', e.target.value)} placeholder={remotePlaceholder} />
            <div className="mt-1 text-[12px] text-muted">
              访问地址：{srv?.addr || '服务端'}:{f.remote_port || remotePlaceholder}
              {srv?.allow_ports && `（服务端允许 ${srv.allow_ports}）`}
            </div>
          </div>
        )}
        <label className="flex items-center gap-2 text-body">
          <input type="checkbox" checked={f.enabled} onChange={(e) => set('enabled', e.target.checked)} /> 启用
        </label>
        {f.type !== 'http' && (f.local_port === '22' || f.local_port === '3389') && (
          <Notice tone="warn">该端口会直接暴露在公网上，请确认已关闭密码登录或使用强密码；仅自己访问时更推荐用 Tailscale。</Notice>
        )}
        {err && <div className="whitespace-pre-wrap text-tone-error">{err}</div>}
      </fieldset>
      <div className="mt-4 flex justify-end">
        <button className="ui-btn ui-btn-primary" disabled={busy || !f.client_id} onClick={save}>
          {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} {isNew ? '创建并生效' : '保存并生效'}
        </button>
      </div>
    </Modal>
  )
}
