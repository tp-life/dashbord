import { useState } from 'react'
import { ArrowUpCircle, Download, FileCode2, Gauge, Globe, Play, ScrollText, Settings2, ShieldCheck, Square, Loader2, Pencil, Plus, RefreshCw, RotateCw, Server, Trash2 } from 'lucide-react'
import { api, formatBytes } from '../../../api'
import { useShell } from '../../../shell/context'
import { openDeployHost } from '../../../shell/live'
import { ServerConfigViewer, ServerSettingsModal } from './ServerSettings'
import { ConnectGuide, ServerProxyList } from './ConnectGuide'
import { ExternalExportModal, FrpLogsModal } from './FrpOpsModals'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, RowMenu, StatGrid, StatTile, Tag } from '../../../ui/kit'
import { type FrpServer, serverLabel, ServerName, type FrpData, useLivePolling, Modal, HostPicker, LoadingOrError } from './FrpPages'

const FRP_SERVERS = { module: 'network', tab: 'frp-servers' }
export function FrpServersTab({ data, active }: { data: FrpData; active: boolean }) {
  const { notify, confirm } = useShell()
  const [picker, setPicker] = useState(false)
  const [addExternal, setAddExternal] = useState(false)
  const [editAddr, setEditAddr] = useState<FrpServer | null>(null)
  const [settings, setSettings] = useState<FrpServer | null>(null)
  const [viewConfig, setViewConfig] = useState<FrpServer | null>(null)
  const [logsOf, setLogsOf] = useState<FrpServer | null>(null)
  const [exportOf, setExportOf] = useState<FrpServer | null>(null)
  const [enabling, setEnabling] = useState('')
  const [latestVer, setLatestVer] = useState('')
  const [checkingVer, setCheckingVer] = useState(false)
  const [upgradingId, setUpgradingId] = useState('')
  useLivePolling(data, active, 'servers')
  const { ov, serverLive } = data
  if (!ov) return <LoadingOrError data={data} />

  const checkUpdates = async () => {
    setCheckingVer(true)
    try {
      const r = await api<{ latest: string }>('/api/frp/releases/check')
      setLatestVer(r.latest || '')
      notify(`最新官方 frp 版本：v${r.latest}`)
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setCheckingVer(false)
    }
  }

  const controlServer = async (s: FrpServer, action: 'start' | 'stop' | 'restart') => {
    try {
      await api(`/api/frp/servers/${s.id}/control`, { method: 'POST', body: JSON.stringify({ action }) })
      notify(`已向 ${serverLabel(s)} 发送 ${action} 指令`)
      data.refreshLive(ov, 'servers')
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const upgradeServer = (s: FrpServer) =>
    confirm({
      title: `原地升级 frps · ${serverLabel(s)}`,
      description: `将下载官方校验版 ${latestVer ? `v${latestVer}` : '最新版'} 替换 /usr/local/bin/frps 并重启服务，保留全部配置与隧道；失败会自动回滚。`,
      confirmLabel: '开始升级',
      onConfirm: async () => {
        setUpgradingId(s.id)
        try {
          const r = await api<{ version: string }>(`/api/frp/servers/${s.id}/upgrade`, {
            method: 'POST',
            body: JSON.stringify({ version: latestVer || 'latest' }),
          })
          notify(`frps 已升级至 v${r.version}`)
          const next = await data.refresh()
          data.refreshLive(next || ov, 'servers')
        } catch (e: any) {
          notify(e.message, true)
        } finally {
          setUpgradingId('')
        }
      },
    })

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
            <button className="ui-btn" disabled={data.refreshing} onClick={() => data.refreshLive(ov, 'servers')}>
              <RefreshCw className={`h-3.5 w-3.5 ${data.refreshing ? 'animate-spin' : ''}`} /> 刷新
            </button>
            <button className="ui-btn" disabled={checkingVer} onClick={checkUpdates}>
              {checkingVer ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <ArrowUpCircle className="h-3.5 w-3.5" />}
              {latestVer ? `最新 v${latestVer}` : '检查更新'}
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
                    {s.version && (
                      <Tag mono>
                        v{s.version}
                        {latestVer && s.managed && s.version !== latestVer ? ` → v${latestVer}` : ''}
                      </Tag>
                    )}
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
                            { label: '导出外部设备配置', icon: Download, onClick: () => setExportOf(s) },
                            { label: '修改连接信息', icon: Pencil, onClick: () => setEditAddr(s) },
                            { label: '删除记录', icon: Trash2, danger: true, separator: true, onClick: () => remove(s) },
                          ]
                        : [
                            { label: '配置', icon: Settings2, onClick: () => setSettings(s) },
                            { label: '查看配置文件', icon: FileCode2, onClick: () => setViewConfig(s) },
                            { label: '查看运行日志', icon: ScrollText, onClick: () => setLogsOf(s) },
                            { label: '导出外部设备配置', icon: Download, onClick: () => setExportOf(s) },
                            { label: '启动服务端', icon: Play, separator: true, onClick: () => controlServer(s, 'start') },
                            { label: '重启服务端', icon: RotateCw, onClick: () => controlServer(s, 'restart') },
                            { label: '停止服务端', icon: Square, onClick: () => controlServer(s, 'stop') },
                            ...(s.managed
                              ? [
                                  {
                                    label: upgradingId === s.id ? '升级中…' : `原地升级${latestVer ? ` (v${latestVer})` : ''}`,
                                    icon: ArrowUpCircle,
                                    disabled: upgradingId === s.id,
                                    onClick: () => upgradeServer(s),
                                  },
                                ]
                              : []),
                            { label: !s.host_name ? '修改连接信息' : '修改客户端连接地址', icon: Pencil, separator: true, onClick: () => setEditAddr(s) },
                            ...(!s.managed && !s.dashboard_port ? [{ label: '开启管理 API', icon: Gauge, onClick: () => enableAPI(s) }] : []),
                            s.managed
                              ? { label: '重新安装', icon: RotateCw, onClick: () => openDeployHost({ kind: 'frp', mode: 'frps', hostId: s.host_id, from: FRP_SERVERS }) }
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
      {logsOf && (
        <FrpLogsModal
          title={`frps 运行日志 · ${serverLabel(logsOf)}`}
          endpoint={`/api/frp/servers/${logsOf.id}/logs`}
          onClose={() => setLogsOf(null)}
        />
      )}
      {exportOf && <ExternalExportModal server={exportOf} onClose={() => setExportOf(null)} />}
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
