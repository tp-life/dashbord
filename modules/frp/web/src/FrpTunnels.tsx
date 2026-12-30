import { useContext, useEffect, useMemo, useRef, useState } from 'react'
import { Cable, Copy, ExternalLink, Globe, Loader2, Pencil, Play, Plus, RefreshCw, Search, Server, Square, Trash2, X } from 'lucide-react'
import { switchProxy } from './proxySwitch'
import { CopyText } from './ConnectGuide'
import { QuickExposeModal } from './QuickExposeModal'
import { localTarget, opensInBrowser, publicAddr, randomPassword, servesItself, suggestPort, tunnelOptions, uniqueName, type FrpPlugin, type TunnelOptions } from './tunnelUtil'
import { PathPickButton } from './runtime'
import { api } from './runtime'
import { useShell } from './runtime'
import { openDeployHost } from './runtime'
import { FrpMachinesV1, type Installation, type MachineChoice } from './networkMachines'
import { EmptyState, Notice, Page, PageHeader, Pill, RowMenu, Segmented, Tag, type Tone } from './runtime'
import { type FrpServer, type FrpProxy, isP2P, type Overview, type ProbeResult, CLIENT_STATE, clientLabel, serverLabel, ClientName, type FrpData, useLivePolling, Modal, LoadingOrError, type EditorMode } from './FrpPages'

const TYPE_LABEL: Record<FrpProxy['type'], string> = {
  tcp: 'TCP',
  udp: 'UDP',
  http: 'HTTP',
  https: 'HTTPS',
  tcpmux: 'TCPMux',
  stcp: 'P2P · 中转',
  xtcp: 'P2P · 直连',
  sudp: 'P2P · UDP',
  visitor: 'P2P 访问端',
}

export { publicAddr }

type TunnelDraft = Partial<FrpProxy> & { copy_from?: string }

// ---------- data hook ----------

export function FrpTunnelsTab({ data, active }: { data: FrpData; active: boolean }) {
  const { notify, confirm } = useShell()
  const [editing, setEditing] = useState<TunnelDraft | null>(null)
  const [exposing, setExposing] = useState(false)
  const [busy, setBusy] = useState('')
  const [query, setQuery] = useState('')
  const [typeFilter, setTypeFilter] = useState<'all' | 'tcp' | 'udp' | 'http' | 'p2p' | 'visitor'>('all')
  const [clientFilter, setClientFilter] = useState('')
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

  /** 接收 p（FrpProxy，当前行），返回 Promise<void>。失败仅提示并重新读取，避免重试反转已生效的开关。 */
  const toggle = async (p: FrpProxy) => {
    if (busy) return
    setBusy(p.id)
    try {
      const r = await switchProxy(p)
      notify(r.warning || (p.enabled ? '已停用' : '已启用'), Boolean(r.warning))
    } catch (error) {
      notify(error instanceof Error ? error.message : '切换隧道失败，请核对状态', true)
    } finally {
      const next = await data.refresh()
      if (next) void data.refreshLive(next, 'clients')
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
          const next = await data.refresh()
          data.refreshLive(next || ov, 'clients')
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
          <>
            <button
              type="button"
              className="ui-btn"
              disabled={data.refreshing}
              onClick={async () => {
                const next = await data.refresh()
                data.refreshLive(next || ov, 'all')
              }}
            >
              <RefreshCw className={`h-3.5 w-3.5 ${data.refreshing ? 'animate-spin' : ''}`} /> 刷新
            </button>
            <button className="ui-btn" disabled={ov.servers.length === 0} onClick={() => setEditing({ client_id: ov.clients[0]?.id, type: 'tcp', enabled: true })}>
              <Plus className="h-3.5 w-3.5" /> 新建隧道
            </button>
            <button
              className="ui-btn ui-btn-primary"
              disabled={ov.servers.length === 0 || Boolean(ov.local_unsupported)}
              title={ov.local_unsupported || '从本机正在运行的 Web 服务中选一个，生成公网地址'}
              onClick={() => setExposing(true)}
            >
              <Globe className="h-3.5 w-3.5" /> 暴露本地 Web
            </button>
          </>
        }
      />
      {ov.servers.length === 0 ? (
        <EmptyState
          icon={Cable}
          title="还没有服务端"
          description="隧道需要一台有公网 IP 的 frps 服务端，先添加一个。"
          action={
            <a href="#network/frp-servers" className="ui-btn ui-btn-primary">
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
            <div className="flex flex-wrap justify-center gap-2">
              {!ov.local_unsupported && (
                <button className="ui-btn ui-btn-primary" onClick={() => setExposing(true)}>
                  <Globe className="h-3.5 w-3.5" /> 暴露本地 Web
                </button>
              )}
              <button className="ui-btn" onClick={() => setEditing({ client_id: ov.clients[0]?.id, type: 'tcp', enabled: true })}>
                <Plus className="h-3.5 w-3.5" /> 新建隧道
              </button>
            </div>
          }
        />
      ) : (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative min-w-[200px] flex-1 max-w-xs">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
              <input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="搜索隧道名、端口、域名..."
                className="ui-input-sm pl-8 pr-7"
              />
              {query && (
                <button type="button" onClick={() => setQuery('')} className="absolute right-2 top-1/2 -translate-y-1/2 text-muted hover:text-ink" aria-label="清空">
                  <X className="h-3.5 w-3.5" />
                </button>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-1">
              {(
                [
                  ['all', '全部'],
                  ['tcp', 'TCP'],
                  ['udp', 'UDP'],
                  ['http', 'HTTP'],
                  ['p2p', 'P2P'],
                  ['visitor', '访问端'],
                ] as const
              ).map(([k, label]) => (
                <button
                  key={k}
                  type="button"
                  onClick={() => setTypeFilter(k)}
                  className={`rounded-md px-2.5 py-1 text-[12px] transition ${
                    typeFilter === k ? 'bg-primary text-on-primary font-medium' : 'bg-surface-sunken text-muted hover:text-ink'
                  }`}
                >
                  {label}
                </button>
              ))}
            </div>
            {ov.clients.length > 1 && (
              <select value={clientFilter} onChange={(e) => setClientFilter(e.target.value)} className="ui-select-sm w-auto">
                <option value="">全部客户端</option>
                {ov.clients.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.local ? `本机 (${c.name})` : c.host_name || c.name}
                  </option>
                ))}
              </select>
            )}
          </div>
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
              {ov.proxies
                .filter((p) => {
                  if (clientFilter && p.client_id !== clientFilter) return false
                  if (typeFilter === 'p2p' && !isP2P(p.type)) return false
                  if (typeFilter !== 'all' && typeFilter !== 'p2p' && p.type !== typeFilter) return false
                  if (query.trim()) {
                    const q = query.trim().toLowerCase()
                    const addr = publicAddr(p, serverOf[p.client_id]).toLowerCase()
                    const hay = `${p.name} ${p.type} ${localTarget(p)} ${p.remote_port} ${p.subdomain} ${addr}`.toLowerCase()
                    if (!hay.includes(q)) return false
                  }
                  return true
                })
                .map((p) => {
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
                      <span className="block max-w-[260px] truncate" title={localTarget(p)}>
                        {localTarget(p)}
                      </span>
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
                      ) : addr && opensInBrowser(p) ? (
                        <div className="flex items-center gap-1.5">
                          <a href={addr} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-tone-info hover:underline">
                            {addr.replace('https://', '')} <ExternalLink className="h-3 w-3" />
                          </a>
                          <CopyText text={addr} />
                        </div>
                      ) : addr ? (
                        <div className="flex items-center gap-1.5">
                          <span className="text-body">{addr}</span>
                          <CopyText text={addr} />
                        </div>
                      ) : (
                        <span className="text-muted">—</span>
                      )}
                    </td>
                    <td>
                      {st ? (
                        <div className="space-y-0.5">
                          <Pill tone={st.tone} dot>
                            {st.label}
                          </Pill>
                          {st.title && (st.tone === 'error' || st.tone === 'warn') && (
                            <div className="max-w-[240px] whitespace-normal text-[11px] leading-snug text-muted">{st.title}</div>
                          )}
                        </div>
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
                            ...(p.type !== 'visitor' ? [{ label: '复制隧道', icon: Copy, onClick: () => setEditing(copyOf(p, ov)) }] : []),
                            { label: p.enabled ? '停用' : '启用', icon: p.enabled ? Square : Play, disabled: Boolean(busy) || !p.revision, onClick: () => toggle(p) },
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
        </div>
      )}
      {exposing && (
        <QuickExposeModal
          open
          onClose={() => setExposing(false)}
          onExposed={async () => {
            const next = await data.refresh()
            data.refreshLive(next || ov, 'clients')
          }}
        />
      )}
      {editing && (
        <TunnelEditor
          initial={editing}
          ov={ov}
          serverLive={data.serverLive}
          onClose={() => setEditing(null)}
          onSaved={async () => {
            const next = await data.refresh()
            data.refreshLive(next || ov, 'clients')
          }}
        />
      )}
    </Page>
  )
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

/** A new-tunnel draft with the settings of p, minus what must be unique on the server. */
function copyOf(p: FrpProxy, ov: Overview): TunnelDraft {
  const { custom_domains: _, ...opts } = tunnelOptions(p)
  return {
    client_id: p.client_id,
    type: p.type,
    local_ip: p.local_ip,
    local_port: p.local_port,
    enabled: true,
    has_http_pass: p.has_http_pass,
    options_json: Object.keys(opts).length > 0 ? JSON.stringify(opts) : '',
    name: uniqueName(`${p.name}-copy`, ov.proxies.filter((x) => x.client_id === p.client_id).map((x) => x.name)),
    copy_from: p.id,
  }
}

const PLUGIN_LABEL: Record<FrpPlugin, string> = {
  '': '本地端口',
  http2https: '本地 HTTPS 服务',
  static_file: '共享文件夹',
  socks5: 'SOCKS5 代理',
  http_proxy: 'HTTP 代理',
}

/** What a tunnel of this kind can forward to. */
function pluginsFor(mode: EditorMode, webType: string, p2p: string): FrpPlugin[] {
  if (mode === 'http' && webType === 'http') return ['', 'http2https', 'static_file']
  if (mode === 'tcp') return ['', 'static_file', 'socks5', 'http_proxy']
  if (mode === 'p2p' && p2p !== 'sudp') return ['', 'socks5', 'http_proxy']
  return ['']
}

const splitList = (s: string) =>
  s
    .split(/[,，\s]+/)
    .map((x) => x.trim())
    .filter(Boolean)

interface Preset {
  key: string
  label: string
  hint: string
  mode: EditorMode
  name: string
  port: number
  p2p?: 'xtcp' | 'stcp'
  plugin?: FrpPlugin
}

const PRESETS: Preset[] = [
  { key: 'ssh', label: 'SSH', hint: 'TCP · 本地 22，公网端口登录', mode: 'tcp', name: 'ssh', port: 22 },
  { key: 'web', label: '网站 Web', hint: 'HTTPS 子域名 · 本地 3000', mode: 'http', name: 'web', port: 3000 },
  { key: 'https', label: '本地 HTTPS 服务', hint: 'NAS、路由器等自带证书的后台', mode: 'http', name: 'nas', port: 443, plugin: 'http2https' },
  { key: 'files', label: '共享文件夹', hint: '在浏览器里下载，带密码', mode: 'tcp', name: 'files', port: 0, plugin: 'static_file' },
  { key: 'socks', label: '代理进内网', hint: 'SOCKS5 · 访问这台机器所在的局域网', mode: 'tcp', name: 'socks', port: 0, plugin: 'socks5' },
  { key: 'rdp', label: '远程桌面', hint: 'TCP · Windows RDP 3389', mode: 'tcp', name: 'rdp', port: 3389 },
  { key: 'vnc', label: 'VNC / 屏幕共享', hint: 'TCP · 5900', mode: 'tcp', name: 'vnc', port: 5900 },
  { key: 'p2p-ssh', label: '点对点 SSH', hint: '不开放公网端口，只有访问端能连', mode: 'p2p', name: 'ssh-p2p', port: 22, p2p: 'xtcp' },
  { key: 'p2p-rdp', label: '点对点远程桌面', hint: '经服务器中转，稳定', mode: 'p2p', name: 'rdp-p2p', port: 3389, p2p: 'stcp' },
  { key: 'visitor', label: '访问点对点隧道', hint: '在这台机器上打开别处的 P2P 隧道', mode: 'visitor', name: '', port: 0 },
]

function modeOf(t?: FrpProxy['type']): EditorMode {
  if (t === 'stcp' || t === 'xtcp' || t === 'sudp') return 'p2p'
  if (t === 'https' || t === 'tcpmux') return 'http'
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

function TunnelEditor({
  initial,
  ov,
  serverLive,
  onClose,
  onSaved,
}: {
  initial: TunnelDraft
  ov: Overview
  serverLive?: Record<string, { proxies?: { type: string; status: string; access?: string[] }[] }>
  onClose: () => void
  onSaved: () => void
}) {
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
  const machines = useContext(FrpMachinesV1)
  const currentMachines = useRef(machines)
  const [hosts, setHosts] = useState<MachineChoice[]>([])
  const [serverId, setServerId] = useState(ov.servers[0]?.id || '')
  const [step, setStep] = useState('')
  const [installedClient, setInstalledClient] = useState('')
  const [installFailedHost, setInstallFailedHost] = useState('')
  const [probe, setProbe] = useState<(ProbeResult & { key: string }) | null>(null)
  const parsedOpts = useMemo(() => tunnelOptions(initial), [initial])
  const [showAdvanced, setShowAdvanced] = useState(
    Boolean(
      Object.keys(parsedOpts).some((k) => !k.startsWith('plugin') && k !== 'custom_domains' && !(k === 'http_user' && servesItself(parsedOpts.plugin))) ||
        initial.fallback_to ||
        (initial.has_http_pass && !servesItself(parsedOpts.plugin)) ||
        initial.type === 'https' ||
        initial.type === 'tcpmux' ||
        initial.type === 'sudp',
    ),
  )
  const [f, setF] = useState({
    client_id: startClient,
    name: initial.name || (initialTarget ? `${initialTarget.name}-visit` : ''),
    p2p: (initial.type === 'stcp' || initial.type === 'sudp' ? initial.type : 'xtcp') as 'xtcp' | 'stcp' | 'sudp',
    webType: (initial.type === 'https' || initial.type === 'tcpmux' ? initial.type : 'http') as 'http' | 'https' | 'tcpmux',
    local_ip: initial.local_ip || '127.0.0.1',
    local_port: initial.local_port ? String(initial.local_port) : '',
    remote_port: initial.remote_port ? String(initial.remote_port) : '',
    subdomain: initial.subdomain || '',
    secret_key: '',
    target_id: initial.target_id || '',
    bind_port: initial.bind_port ? String(initial.bind_port) : '',
    fallback_to: initial.fallback_to || '',
    custom_domains: Array.isArray(parsedOpts.custom_domains) ? parsedOpts.custom_domains.join(', ') : '',
    locations: Array.isArray(parsedOpts.locations) ? parsedOpts.locations.join(', ') : '',
    http_user: parsedOpts.http_user || '',
    http_pass: '',
    plugin: (parsedOpts.plugin || '') as FrpPlugin,
    plugin_path: parsedOpts.plugin_path || '',
    plugin_strip_prefix: parsedOpts.plugin_strip_prefix || '',
    request_headers: Object.entries(parsedOpts.request_headers || {})
      .map(([k, v]) => `${k}: ${v}`)
      .join('\n'),
    host_header_rewrite: parsedOpts.host_header_rewrite || '',
    use_encryption: Boolean(parsedOpts.use_encryption),
    use_compression: Boolean(parsedOpts.use_compression),
    bandwidth_limit: parsedOpts.bandwidth_limit || '',
    proxy_protocol_version: parsedOpts.proxy_protocol_version || '',
    health_check_type: parsedOpts.health_check_type || '',
    health_check_url: parsedOpts.health_check_url || '',
    health_check_interval: parsedOpts.health_check_interval ? String(parsedOpts.health_check_interval) : '',
    health_check_timeout: parsedOpts.health_check_timeout ? String(parsedOpts.health_check_timeout) : '',
    health_check_max_failed: parsedOpts.health_check_max_failed ? String(parsedOpts.health_check_max_failed) : '',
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
    currentMachines.current = machines
    let closed = false
    setHosts([])
    if (isNew && machines) {
      void machines.list().then((rows) => {
        if (!closed) setHosts(rows)
      }).catch(() => {
        if (!closed) setHosts([])
      })
    }
    // 弹窗关闭或授权撤下后立即停止观察，不能自动重新提交安装。
    return () => {
      closed = true
      currentMachines.current = null
    }
  }, [isNew, machines])
  const plugins = pluginsFor(mode, f.webType, f.p2p)
  const plugin: FrpPlugin = plugins.includes(f.plugin) ? f.plugin : ''
  const selfServed = servesItself(plugin)
  const probeKey = `${machine}|${f.local_ip}|${f.local_port}`
  useEffect(() => {
    const port = Number(f.local_port)
    if (!machine || selfServed || mode === 'visitor' || mode === 'udp' || !Number.isInteger(port) || port <= 0 || port > 65535) {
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
  }, [probeKey, mode, selfServed])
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
  const remotePlaceholder = String(suggestPort(ov, srv, type, initial.id, serverLive))
  const bindPlaceholder = String(suggestBindPort(ov, f.client_id, initial.id))
  // P2P tunnels a visitor on this client can open: other clients on the same server.
  const targets = ov.proxies.filter((p) => {
    if (!isP2P(p.type)) return false
    const owner = ov.clients.find((c) => c.id === p.client_id)
    return owner && owner.id !== f.client_id && owner.server_id === srv?.id
  })
  const target = ov.proxies.find((p) => p.id === f.target_id)
  const targetClient = target && ov.clients.find((c) => c.id === target.client_id)

  const autoName = selfServed ? { static_file: 'files', socks5: 'socks', http_proxy: 'proxy' }[plugin as 'socks5'] : defaultTunnelName(mode, type, f.local_port, target?.name)

  /** Shared folders and proxies start with a login: they must not be open by accident. */
  const loginFor = (v: FrpPlugin | undefined, x: typeof f) =>
    servesItself(v) && !x.http_pass && !initial.has_http_pass ? { http_user: x.http_user || 'admin', http_pass: randomPassword() } : {}
  const pickPlugin = (v: FrpPlugin) => {
    setErr('')
    setF((x) => ({ ...x, plugin: v, ...loginFor(v, x) }))
  }

  const applyPreset = (p: Preset) => {
    setPreset(p.key)
    setErr('')
    if (p.mode === 'http' && !srv?.subdomain_host) {
      // Without a subdomain root a plain TCP port works for both: it passes HTTPS through as is.
      setMode('tcp')
      setF((x) => ({ ...x, name: x.name || p.name, local_port: String(p.port), plugin: '' }))
      return
    }
    setMode(p.mode)
    setF((x) => ({
      ...x,
      name: p.name || x.name,
      local_port: p.port ? String(p.port) : x.local_port,
      p2p: p.p2p || x.p2p,
      webType: 'http',
      plugin: p.plugin || '',
      ...loginFor(p.plugin, x),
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
      if (!machines || currentMachines.current !== machines || !freeHosts.some((h) => h.id === hostId)) {
        throw new Error('机器目录不可用或目标已失效，请重新选择')
      }
      // 安装接口由 FRP 自己提供。任务由部署管理，仅通过状态端口观察，失败或超时后不重发安装。
      let task = await api<Installation>(`/api/hosts/${encodeURIComponent(hostId)}/frpc`, { method: 'POST', body: JSON.stringify({ server_id: serverId }) })
      const deadline = Date.now() + 15 * 60 * 1000
      while (task.status === 'running') {
        await new Promise((resolve) => window.setTimeout(resolve, 1500))
        if (currentMachines.current !== machines) throw new Error('机器目录已关闭，请核对安装结果')
        if (Date.now() >= deadline) throw new Error('等待安装超时，请在机器页面核对任务进度')
        task = await machines.installation(task.id, hostId)
      }
      if (currentMachines.current !== machines) throw new Error('请重新确认安装结果')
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
      name = autoName
      setF((x) => ({ ...x, name }))
    }
    if (!/^[A-Za-z0-9][A-Za-z0-9_-]{0,62}$/.test(name)) {
      setErr(`隧道名称「${name}」只能用英文字母、数字、_ 和 -，且以字母或数字开头（不能有中文、空格或点）`)
      return
    }
    const headers: [string, string][] = []
    for (const line of f.request_headers.split('\n')) {
      if (!line.trim()) continue
      const i = line.indexOf(':')
      if (i <= 0) {
        setErr(`请求头「${line.trim()}」格式不正确，应为 名称: 值`)
        return
      }
      headers.push([line.slice(0, i).trim(), line.slice(i + 1).trim()])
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
    const actualType = mode === 'p2p' ? f.p2p : mode === 'http' ? f.webType : mode
    const extraOpts: TunnelOptions = {}
    if (mode === 'http') {
      const cds = splitList(f.custom_domains)
      if (cds.length > 0) extraOpts.custom_domains = cds
      const locs = splitList(f.locations)
      if (locs.length > 0) extraOpts.locations = locs
      if (f.host_header_rewrite.trim()) extraOpts.host_header_rewrite = f.host_header_rewrite.trim()
      if (f.webType === 'http' && headers.length > 0) extraOpts.request_headers = Object.fromEntries(headers)
    }
    if ((mode === 'http' || selfServed) && f.http_user.trim()) extraOpts.http_user = f.http_user.trim()
    if (plugin) extraOpts.plugin = plugin
    if (plugin === 'static_file') {
      extraOpts.plugin_path = f.plugin_path.trim()
      if (f.plugin_strip_prefix.trim()) extraOpts.plugin_strip_prefix = f.plugin_strip_prefix.trim()
    }
    if (f.use_encryption) extraOpts.use_encryption = true
    if (f.use_compression) extraOpts.use_compression = true
    if (f.bandwidth_limit.trim()) extraOpts.bandwidth_limit = f.bandwidth_limit.trim()
    if (f.proxy_protocol_version) extraOpts.proxy_protocol_version = f.proxy_protocol_version
    if (f.health_check_type && !selfServed) {
      extraOpts.health_check_type = f.health_check_type
      if (f.health_check_type === 'http' && f.health_check_url.trim()) extraOpts.health_check_url = f.health_check_url.trim()
      if (Number(f.health_check_interval)) extraOpts.health_check_interval = Number(f.health_check_interval)
      if (Number(f.health_check_timeout)) extraOpts.health_check_timeout = Number(f.health_check_timeout)
      if (Number(f.health_check_max_failed)) extraOpts.health_check_max_failed = Number(f.health_check_max_failed)
    }
    const withLogin = mode === 'http' || selfServed
    // Removing the user name removes the login; a tunnel that only ever had a password keeps it.
    const dropLogin = withLogin && !f.http_user.trim() && !f.http_pass && Boolean(parsedOpts.http_user)

    const body = {
      client_id: clientId,
      name,
      type: actualType,
      enabled: f.enabled,
      local_ip: f.local_ip,
      local_port: mode === 'visitor' || selfServed ? 0 : Number(f.local_port) || 0,
      remote_port: mode === 'tcp' || mode === 'udp' ? Number(f.remote_port || remotePlaceholder) || 0 : 0,
      subdomain: mode === 'http' ? f.subdomain : '',
      secret_key: mode === 'p2p' ? f.secret_key : '',
      target_id: mode === 'visitor' ? f.target_id : '',
      bind_port: mode === 'visitor' ? Number(f.bind_port || bindPlaceholder) || 0 : 0,
      fallback_to: mode === 'visitor' ? f.fallback_to.trim() : '',
      options_json: JSON.stringify(extraOpts), // "{}" clears them; an empty string would keep the old ones
      http_pass: withLogin ? f.http_pass : '',
      clear_http_pass: dropLogin,
      copy_from: initial.copy_from || '',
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

  const localFields = selfServed ? (
    <div className="space-y-3">
      {plugin === 'static_file' && (
        <div className="grid grid-cols-3 gap-3">
          <div className="col-span-2">
            <label className="ui-label">要共享的文件夹</label>
            <div className="flex items-center gap-1.5">
              <input
                className="ui-input font-mono"
                value={f.plugin_path}
                onChange={(e) => set('plugin_path', e.target.value)}
                placeholder={client?.local || machine === 'local' ? '~/Downloads/share' : '/srv/share'}
              />
              {(client?.local || machine === 'local') && <PathPickButton directory current={f.plugin_path} onPick={(v: string) => set('plugin_path', v)} />}
            </div>
            <div className="mt-1 text-[12px] text-muted">{whereLabel}上的绝对路径；里面的所有文件和子目录都能被下载</div>
          </div>
          <div>
            <label className="ui-label">URL 前缀（可选）</label>
            <input className="ui-input font-mono" value={f.plugin_strip_prefix} onChange={(e) => set('plugin_strip_prefix', e.target.value)} placeholder="static" />
          </div>
        </div>
      )}
      <div className="grid grid-cols-2 gap-3">
        <div>
          <label className="ui-label">访问用户名</label>
          <input className="ui-input font-mono" value={f.http_user} onChange={(e) => set('http_user', e.target.value)} placeholder="admin" autoComplete="off" />
        </div>
        <div>
          <label className="ui-label">访问密码{initial.has_http_pass ? '（已设置）' : ''}</label>
          <div className="flex items-center gap-1.5">
            <input
              className="ui-input font-mono"
              value={f.http_pass}
              onChange={(e) => set('http_pass', e.target.value)}
              placeholder={initial.has_http_pass ? '留空保持不变' : '至少 8 位'}
              autoComplete="off"
            />
            <button type="button" className="ui-btn shrink-0" onClick={() => set('http_pass', randomPassword())}>
              生成
            </button>
            {f.http_pass && <CopyText text={f.http_pass} />}
          </div>
        </div>
      </div>
      {plugin === 'static_file' ? (
        !f.http_user.trim() && !f.http_pass && <Notice tone="warn">没有设置密码：知道地址的人都能下载这个文件夹里的内容。</Notice>
      ) : (
        <Notice tone={mode === 'tcp' ? 'warn' : 'info'}>
          使用者能通过{whereLabel}访问它所在网络里的设备。
          {mode === 'tcp' ? '端口在公网上，必须设置密码；密码会明文传输，只给自己用时更推荐「点对点 P2P」。' : '只有持有访问密钥的访问端能连接。'}
        </Notice>
      )}
    </div>
  ) : (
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
            <input className="ui-input font-mono" value={f.name} onChange={(e) => set('name', e.target.value)} placeholder={`留空自动命名：${autoName}`} />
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
          <>
            {plugins.length > 1 && (
              <div>
                <label className="ui-label">转发到</label>
                <Segmented value={plugin} onChange={pickPlugin} options={plugins.map((v) => ({ value: v, label: PLUGIN_LABEL[v] }))} />
                {plugin === 'http2https' && <div className="mt-1 text-[12px] text-muted">用于只提供 HTTPS 的服务；不校验它的证书，自签名证书也可以。</div>}
              </div>
            )}
            {localFields}
          </>
        )}

        {mode === 'http' && (
          <div className="space-y-2.5">
            <div className="flex items-center justify-between">
              <label className="ui-label mb-0">Web 协议类型</label>
              <Segmented
                value={f.webType}
                onChange={(v) => set('webType', v)}
                options={[
                  { value: 'http', label: 'HTTP' },
                  { value: 'https', label: 'HTTPS (SNI)' },
                  { value: 'tcpmux', label: 'TCPMux' },
                ]}
              />
            </div>
            {srv?.subdomain_host && (
              <div>
                <label className="ui-label">子域名（可选，若填写自定义域名可留空）</label>
                <div className="flex items-center gap-1.5">
                  <input className="ui-input font-mono" value={f.subdomain} onChange={(e) => set('subdomain', e.target.value.toLowerCase())} placeholder="demo" />
                  <span className="shrink-0 font-mono text-muted">.{srv.subdomain_host}</span>
                </div>
                {f.subdomain && (
                  <div className="mt-1 text-[12px] text-muted">通过 https://{f.subdomain}.{srv.subdomain_host} 访问，证书由服务端的 Caddy 自动申请。</div>
                )}
              </div>
            )}
            <div>
              <label className="ui-label">自定义域名（customDomains，多个用逗号分隔）</label>
              <input
                className="ui-input font-mono"
                value={f.custom_domains}
                onChange={(e) => set('custom_domains', e.target.value)}
                placeholder="例如 app.example.com, demo.example.com"
              />
              {!srv?.subdomain_host && (
                <div className="mt-1 text-[12px] text-muted">当前服务端未配置泛域名根域，可通过自定义域名直接绑定。</div>
              )}
            </div>
          </div>
        )}

        {(mode === 'tcp' || mode === 'udp') && (
          <div>
            <label className="ui-label">远程端口</label>
            <input className="ui-input font-mono" value={f.remote_port} onChange={(e) => set('remote_port', e.target.value)} placeholder={remotePlaceholder} />
            <div className="mt-1 text-[12px] text-muted">
              访问地址：{plugin === 'socks5' ? 'socks5://' : selfServed ? 'http://' : ''}{srv?.addr || '服务端'}:{f.remote_port || remotePlaceholder}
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
                  { value: 'stcp', label: '中转（stcp）' },
                  { value: 'sudp', label: '安全 UDP（sudp）' },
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

        <div className="rounded-lg border border-hairline-soft bg-surface/40 p-3">
          <button
            type="button"
            onClick={() => setShowAdvanced((v) => !v)}
            className="flex w-full items-center justify-between text-left text-[12px] font-medium text-ink"
          >
            <span>高级选项（加密 / 压缩 / 限速 / Basic Auth / 请求头 / 健康检查 / xtcp 回退）</span>
            <span className="text-[11px] text-muted">{showAdvanced ? '收起' : '展开'}</span>
          </button>
          {showAdvanced && (
            <div className="mt-3 space-y-2.5 border-t border-hairline-soft pt-3">
              {mode === 'visitor' ? (
                <div>
                  <label className="ui-label">xtcp 打洞失败回退访问端（fallbackTo，可选）</label>
                  <input
                    className="ui-input-sm font-mono"
                    value={f.fallback_to}
                    onChange={(e) => set('fallback_to', e.target.value)}
                    placeholder="填写同客户端下某条 stcp 访问端的名称"
                  />
                </div>
              ) : (
                <>
                  <div className="flex flex-wrap gap-4 text-[12px]">
                    <label className="flex items-center gap-1.5">
                      <input type="checkbox" checked={f.use_encryption} onChange={(e) => set('use_encryption', e.target.checked)} /> 端到端加密
                    </label>
                    <label className="flex items-center gap-1.5">
                      <input type="checkbox" checked={f.use_compression} onChange={(e) => set('use_compression', e.target.checked)} /> 流量压缩
                    </label>
                  </div>
                  <div className="grid grid-cols-2 gap-2.5">
                    <div>
                      <label className="ui-label">限速（bandwidthLimit）</label>
                      <input className="ui-input-sm font-mono" value={f.bandwidth_limit} onChange={(e) => set('bandwidth_limit', e.target.value)} placeholder="如 2MB 或 500KB" />
                    </div>
                    <div>
                      <label className="ui-label">Proxy Protocol（透传真实 IP）</label>
                      <select className="ui-select-sm" value={f.proxy_protocol_version} onChange={(e) => set('proxy_protocol_version', e.target.value)}>
                        <option value="">不启用</option>
                        <option value="v1">v1</option>
                        <option value="v2">v2</option>
                      </select>
                    </div>
                  </div>
                  {!selfServed && <div className="grid grid-cols-2 gap-2.5">
                    <div>
                      <label className="ui-label">健康检查</label>
                      <select className="ui-select-sm" value={f.health_check_type} onChange={(e) => set('health_check_type', e.target.value)}>
                        <option value="">不启用</option>
                        <option value="tcp">TCP</option>
                        {plugin !== 'http2https' && <option value="http">HTTP</option>}
                      </select>
                    </div>
                    {f.health_check_type === 'http' && (
                      <div>
                        <label className="ui-label">健康检查路径</label>
                        <input className="ui-input-sm font-mono" value={f.health_check_url} onChange={(e) => set('health_check_url', e.target.value)} placeholder="/healthz" />
                      </div>
                    )}
                  </div>}
                  {!selfServed && f.health_check_type && (
                    <div className="grid grid-cols-3 gap-2.5">
                      {(
                        [
                          ['health_check_interval', '间隔（秒）', '默认 10'],
                          ['health_check_timeout', '超时（秒）', '默认 3'],
                          ['health_check_max_failed', '失败几次后下线', '默认 1'],
                        ] as const
                      ).map(([k, label, ph]) => (
                        <div key={k}>
                          <label className="ui-label">{label}</label>
                          <input className="ui-input-sm font-mono" inputMode="numeric" value={f[k]} onChange={(e) => set(k, e.target.value)} placeholder={ph} />
                        </div>
                      ))}
                    </div>
                  )}
                  {mode === 'http' && f.webType === 'http' && (
                    <>
                      <div className="grid grid-cols-2 gap-2.5">
                        <div>
                          <label className="ui-label">路径路由（locations）</label>
                          <input className="ui-input-sm font-mono" value={f.locations} onChange={(e) => set('locations', e.target.value)} placeholder="/, /api" />
                        </div>
                        <div>
                          <label className="ui-label">Host 头重写</label>
                          <input className="ui-input-sm font-mono" value={f.host_header_rewrite} onChange={(e) => set('host_header_rewrite', e.target.value)} placeholder="localhost（开发服务器拒绝公网域名时填）" />
                        </div>
                      </div>
                      <div>
                        <label className="ui-label">附加请求头（每行一个）</label>
                        <textarea
                          className="ui-input h-16 font-mono text-[12px]"
                          value={f.request_headers}
                          onChange={(e) => set('request_headers', e.target.value)}
                          spellCheck={false}
                          placeholder="X-From-Where: frp"
                        />
                      </div>
                      {!selfServed && <div className="grid grid-cols-2 gap-2.5">
                        <div>
                          <label className="ui-label">Basic Auth 用户名</label>
                          <input className="ui-input-sm font-mono" value={f.http_user} onChange={(e) => set('http_user', e.target.value)} placeholder="可选" />
                        </div>
                        <div>
                          <label className="ui-label">Basic Auth 密码{initial.has_http_pass ? '（已设置）' : ''}</label>
                          <input
                            type="password"
                            className="ui-input-sm font-mono"
                            value={f.http_pass}
                            onChange={(e) => set('http_pass', e.target.value)}
                            placeholder={initial.has_http_pass ? '留空保持不变' : '可选'}
                          />
                        </div>
                      </div>}
                    </>
                  )}
                </>
              )}
            </div>
          )}
        </div>

        <label className="flex items-center gap-2 text-body">
          <input type="checkbox" checked={f.enabled} onChange={(e) => set('enabled', e.target.checked)} /> 启用
        </label>
        {!selfServed && (mode === 'tcp' || mode === 'udp') && (f.local_port === '22' || f.local_port === '3389' || f.local_port === '5900') && (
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
