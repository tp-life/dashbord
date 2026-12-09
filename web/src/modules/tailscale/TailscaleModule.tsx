import { useCallback, useEffect, useMemo, useState } from 'react'
import { Activity, AlertTriangle, Cable, Laptop, Server, Terminal, AtSign, Globe, Globe2, KeyRound, LayoutDashboard, Link2, Loader2, LogIn, LogOut, Network, Power, RefreshCw, Route, ShieldCheck, Users } from 'lucide-react'
import { api, formatBytes, formatTime } from '../../api'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, StatGrid, StatTile, StatusDot, Tag } from '../../ui/kit'
import { ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { useRegisterCommands, useShell, type CommandItem } from '../../shell/context'
import { Snippet } from '../proxyd/remote/ui'
import { openDeployHost } from '../../shell/live'
import type { Host } from '../../types'
import { ConnectorStateBanner, ServiceLinkCard, useConnectorSpec, useModuleTab } from '../connectorKit'
import { useFrp } from './frp/FrpPages'
import { FrpServersTab } from './frp/FrpServers'
import { FrpClientsTab } from './frp/FrpClients'
import { FrpTunnelsTab } from './frp/FrpTunnels'
import { startPolling } from '../../hooks/usePolling'

const BASE = '/api/x/tailscale'

interface Peer {
  id: string
  host_name: string
  dns_name: string
  os: string
  ips: string[]
  routes: string[]
  online: boolean
  active: boolean
  direct: boolean
  relay?: string
  exit_node: boolean
  exit_node_option: boolean
  rx_bytes: number
  tx_bytes: number
  last_seen: string
  deploy_host_id?: string
  deploy_host_name?: string
}

interface Prefs {
  control_url: string
  operator_user: string
  want_running: boolean
  accept_routes: boolean
  accept_dns: boolean
  exit_node_id: string
  exit_node_ip: string
  exit_node_allow_lan_access: boolean
  advertise_routes: string[]
  advertise_exit_node: boolean
  shields_up: boolean
  hostname: string
  ssh: boolean
}

interface Status {
  where: string
  remote: boolean
  target_host_id?: string
  version: string
  backend_state: string
  auth_url?: string
  ips: string[]
  tailnet?: string
  magic_dns_suffix?: string
  health?: string[]
  self?: Peer
  peers: Peer[]
  prefs?: Prefs
  prefs_error?: string
  is_operator: boolean
  current_user?: string
  login_servers: string[]
  login_name?: string
  headscale_user?: string
  headscale_host?: string
  register_key?: string
  register_command?: string
}

type Tab = 'overview' | 'peers' | 'login' | 'frp-servers' | 'frp-clients' | 'frp-tunnels'
const TABS: readonly Tab[] = ['overview', 'peers', 'login', 'frp-servers', 'frp-clients', 'frp-tunnels']
const isFrpTab = (t: Tab) => t.startsWith('frp-')

const STATE_LABEL: Record<string, { label: string; cls: string }> = {
  Running: { label: '已连接', cls: 'bg-tone-ok-soft text-tone-ok' },
  Stopped: { label: '已断开', cls: 'bg-surface-sunken text-muted' },
  NeedsLogin: { label: '需要登录', cls: 'bg-tone-warn-soft text-tone-warn' },
  NeedsMachineAuth: { label: '等待管理员批准', cls: 'bg-tone-warn-soft text-tone-warn' },
  Starting: { label: '连接中', cls: 'bg-tone-info-soft text-tone-info' },
  NoState: { label: '未初始化', cls: 'bg-surface-sunken text-muted' },
}

/** Tailscale connector module (CLI-based). */
export function TailscaleModule({ active }: { active: boolean }) {
  const { notify, confirm, connectors } = useShell()
  const bannerShown = connectors.find((c) => c.id === 'tailscale')?.state !== 'ok'
  const [tab, setTab] = useModuleTab<Tab>('tailscale', TABS, 'overview', active)
  const [st, setSt] = useState<Status | null>(null)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState('')
  const { services } = useConnectorSpec('tailscale')
  const frp = useFrp(active)

  const refresh = useCallback(async () => {
    try {
      setSt(await api<Status>(`${BASE}/status`))
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [])

  useEffect(() => {
    if (!active || isFrpTab(tab)) return
    return startPolling(refresh, st?.backend_state === 'NeedsLogin' || st?.backend_state === 'Starting' ? 2500 : 8000)
  }, [active, refresh, st?.backend_state, tab])

  const run = useCallback(
    async (key: string, path: string, body?: any): Promise<string | null> => {
      setBusy(key)
      try {
        const r = await api<{ message?: string }>(`${BASE}${path}`, { method: 'POST', body: JSON.stringify(body ?? {}) })
        if (r.message) notify(r.message.length > 200 ? r.message.slice(0, 200) + '…' : r.message)
        await refresh()
        return r.message || ''
      } catch (e: any) {
        notify(e.message, true)
        return null
      } finally {
        setBusy('')
      }
    },
    [notify, refresh],
  )

  const commands = useMemo<CommandItem[]>(
    () => [
      { id: 'ts-up', category: 'Tailscale', title: 'Tailscale 连接', icon: Power, module: 'tailscale', run: () => run('up', '/up') },
      { id: 'ts-down', category: 'Tailscale', title: 'Tailscale 断开', icon: Power, module: 'tailscale', run: () => run('down', '/down') },
      { id: 'ts-exit-off', category: 'Tailscale', title: 'Tailscale 停用出口节点', icon: Globe2, module: 'tailscale', run: () => run('set', '/set', { exit_node: '' }) },
    ],
    [run],
  )
  useRegisterCommands('tailscale', commands)

  if (!active) return null

  const nav: NavItem<Tab>[] = [
    { id: 'overview', label: '概览', icon: LayoutDashboard, section: 'Tailscale' },
    { id: 'peers', label: '节点', icon: Users, badge: st?.peers.filter((p) => p.online).length, section: 'Tailscale' },
    { id: 'login', label: '账号与登录', icon: KeyRound, alert: st?.backend_state === 'NeedsLogin', badge: st?.backend_state === 'NeedsLogin' ? 1 : undefined, section: 'Tailscale' },
    { id: 'frp-servers', label: '服务端', icon: Server, badge: frp.ov?.servers.length || undefined, section: 'frp 内网穿透' },
    { id: 'frp-clients', label: '客户端', icon: Laptop, badge: frp.ov?.clients.length || undefined, section: 'frp 内网穿透' },
    { id: 'frp-tunnels', label: '隧道', icon: Cable, badge: frp.ov?.proxies.filter((p) => p.enabled).length || undefined, section: 'frp 内网穿透' },
  ]
  const tsTab = !isFrpTab(tab)
  const running = st?.backend_state === 'Running'

  return (
    <ShellLayout
      nav={<SidebarNav items={nav} active={tab} onSelect={setTab} />}
      actions={
        tsTab &&
        st && (
          <button
            type="button"
            disabled={busy === 'up' || busy === 'down'}
            onClick={() =>
              running
                ? confirm({
                    title: '断开 Tailscale',
                    description: st.remote ? `将在 ${st.where} 上断开 Tailscale；如果你正通过 Tailnet 连接这台机器，连接会中断。` : '断开后本机将离开 Tailnet。',
                    confirmLabel: '断开',
                    danger: true,
                    onConfirm: () => {
                      run('down', '/down')
                    },
                  })
                : run('up', '/up')
            }
            className={`ui-btn w-full ${running ? '' : 'ui-btn-primary'}`}
          >
            {busy === 'up' || busy === 'down' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Power className="h-3.5 w-3.5" />}
            {running ? '断开 Tailscale' : '连接 Tailscale'}
          </button>
        )
      }
      footer={<span>{tsTab ? (st ? `${st.where} · tailscale ${st.version}` : 'Tailscale') : 'frp 内网穿透'}</span>}
    >
      {tab === 'frp-servers' && <FrpServersTab data={frp} active={active} />}
      {tab === 'frp-clients' && <FrpClientsTab data={frp} active={active} />}
      {tab === 'frp-tunnels' && <FrpTunnelsTab data={frp} active={active} />}
      {tsTab && <ConnectorStateBanner id="tailscale" />}
      {tsTab && err && !st && (
        <EmptyState
          icon={Network}
          title="无法读取 Tailscale 状态"
          description={bannerShown ? '确认 tailscaled 正在运行后重试；错误详情见上方提示。' : <span className="break-all font-mono text-[12px]">{err}</span>}
          action={
            <button type="button" onClick={refresh} className="ui-btn">
              <RefreshCw className="h-3.5 w-3.5" /> 重试
            </button>
          }
        />
      )}
      {tsTab && !st && !err && <Loader2 className="h-5 w-5 animate-spin text-muted" />}
      {tsTab && st && <OperatorBanner st={st} busy={busy} run={run} />}
      {st && tab === 'overview' && <OverviewTab st={st} busy={busy} run={run} services={services} onRefresh={refresh} />}
      {st && tab === 'peers' && <PeersTab st={st} busy={busy} run={run} />}
      {st && tab === 'login' && <LoginTab st={st} busy={busy} run={run} />}
    </ShellLayout>
  )
}

type RunFn = (key: string, path: string, body?: any) => Promise<string | null>

function OperatorBanner({ st, busy, run }: { st: Status; busy: string; run: RunFn }) {
  if (st.remote || st.is_operator || !st.prefs) return null
  return (
    <div className="mb-4 flex items-start justify-between gap-3 rounded-lg border border-hairline bg-tone-info-soft p-3.5 text-xs text-tone-info">
      <div className="flex items-start gap-2">
        <ShieldCheck className="mt-0.5 h-4 w-4 shrink-0" />
        <div>
          <div className="font-medium">当前用户 {st.current_user} 不是 Tailscale operator</div>
          <div className="mt-0.5 opacity-80">
            修改设置需要 root。授权一次（使用「本机服务 · 设置」中保存的 sudo 密码执行 tailscale set --operator={st.current_user}），之后的操作都不再需要 sudo。
          </div>
        </div>
      </div>
      <button
        type="button"
        disabled={busy === 'op'}
        onClick={() => run('op', '/operator')}
        className="ui-btn ui-btn-primary"
      >
        {busy === 'op' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
        授权当前用户为 operator
      </button>
    </div>
  )
}

function Toggle({ checked, busy, onChange }: { checked: boolean; busy?: boolean; onChange: (v: boolean) => void }) {
  return (
    <button
      type="button"
      disabled={busy}
      onClick={() => onChange(!checked)}
      className={`group relative inline-flex h-[22px] w-10 shrink-0 items-center rounded-full transition-[background-color,transform] duration-[var(--duration-base)] active:scale-[0.95] disabled:opacity-50 ${checked ? 'bg-primary' : 'bg-hairline-strong'}`}
    >
      <span
        className={`inline-block h-[18px] w-[18px] rounded-full bg-white shadow-sm transition-[transform,width] duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-active:w-[20px] ${checked ? 'translate-x-[20px] group-active:translate-x-[18px]' : 'translate-x-0.5'}`}
      />
    </button>
  )
}

function PrefRow({ title, sub, checked, busy, onChange }: { title: string; sub?: string; checked: boolean; busy: boolean; onChange: (v: boolean) => void }) {
  return (
    <div className="flex items-center justify-between gap-3 py-2.5">
      <div>
        <div className="text-xs font-medium text-ink">{title}</div>
        {sub && <div className="text-[12px] text-muted">{sub}</div>}
      </div>
      <Toggle checked={checked} busy={busy} onChange={onChange} />
    </div>
  )
}

function OverviewTab({ st, busy, run, services, onRefresh }: { st: Status; busy: string; run: RunFn; services: any[]; onRefresh: () => void }) {
  const p = st.prefs
  const state = STATE_LABEL[st.backend_state] || { label: st.backend_state, cls: 'bg-surface-strong text-body' }
  const exitPeer = st.peers.find((x) => x.exit_node)
  const [routes, setRoutes] = useState((p?.advertise_routes || []).join(', '))
  useEffect(() => setRoutes((p?.advertise_routes || []).join(', ')), [p?.advertise_routes?.join(',')])
  const [net, setNet] = useState<any>(null)
  const [netBusy, setNetBusy] = useState(false)
  const set = (key: string, body: any) => run('set-' + key, '/set', body)

  return (
    <Page>
      <PageHeader
        title={
          <span className="flex items-center gap-2.5">
            Tailscale <span className={`rounded-full px-2 py-0.5 text-[12px] font-medium ${state.cls}`}>{state.label}</span>
          </span>
        }
        meta={
          <>
            <span>{st.where}</span>
            {st.tailnet && <span className="font-medium text-ink">{st.tailnet}</span>}
            {st.login_name && <span>用户 <span className="font-mono text-ink">{st.login_name}</span></span>}
            {st.current_user && !st.remote && <span>本机用户 <span className="font-mono text-ink">{st.current_user}</span></span>}
            {p?.control_url && <span className="font-mono">{p.control_url}</span>}
          </>
        }
        actions={
          <button type="button" onClick={onRefresh} className="ui-btn ui-btn-lg">
            <RefreshCw className="h-4 w-4" /> 刷新
          </button>
        }
      />

      {st.health && st.health.length > 0 && (
        <Notice tone="warn" icon={AlertTriangle}>
          {st.health.map((h, i) => (
            <div key={i}>{h}</div>
          ))}
        </Notice>
      )}

      <StatGrid>
        <StatTile label="本机地址" icon={Network} value={<span className="font-mono text-[22px]">{st.ips[0] || '—'}</span>} hint={st.ips[1] ? <span className="font-mono">{st.ips[1]}</span> : 'Tailnet IPv4'} />
        <StatTile
          label="在线节点"
          icon={Users}
          value={st.peers.filter((x) => x.online).length}
          unit={`/ ${st.peers.length}`}
          hint={`${st.peers.filter((x) => x.online && x.active && x.direct).length} 个直连`}
          meter={st.peers.length ? (st.peers.filter((x) => x.online).length / st.peers.length) * 100 : 0}
        />
        <StatTile label="出口节点" icon={Globe} value={<span className="text-[22px]">{exitPeer ? exitPeer.host_name : '未使用'}</span>} hint={exitPeer ? '所有流量经此节点出网' : `${st.peers.filter((x) => x.exit_node_option).length} 个节点可作出口`} />
        <StatTile label="MagicDNS" icon={AtSign} value={<span className="block truncate font-mono text-[15px] leading-[30px]">{st.self?.dns_name || '—'}</span>} hint={p?.accept_dns ? '已使用 Tailnet DNS' : '未使用 Tailnet DNS'} />
      </StatGrid>

      <div className="grid gap-4 lg:grid-cols-2">
        <Card title="连接设置" description="修改后立即生效" flush>
          <div className="divide-y divide-hairline-soft px-3.5 sm:px-5">
          {p ? (
            <>
              <div className="flex flex-wrap items-center justify-between gap-3 py-2.5">
                <div>
                  <div className="text-xs font-medium text-ink">出口节点</div>
                  <div className="text-[12px] text-muted">所有流量经所选节点出网</div>
                </div>
                <select
                  className="ui-select-sm max-w-[12rem]"
                  disabled={busy === 'set-exit'}
                  value={exitPeer?.dns_name.split('.')[0] || exitPeer?.host_name || ''}
                  onChange={(e) => set('exit', { exit_node: e.target.value })}
                >
                  <option value="">不使用</option>
                  {st.peers
                    .filter((x) => x.exit_node_option)
                    .map((x) => (
                      <option key={x.id} value={x.ips[0] || x.host_name}>
                        {x.host_name}
                        {!x.online ? '（离线）' : ''}
                      </option>
                    ))}
                </select>
              </div>
              <PrefRow title="使用出口节点时允许访问局域网" checked={p.exit_node_allow_lan_access} busy={busy === 'set-lan'} onChange={(v) => set('lan', { exit_node_allow_lan_access: v })} />
              <PrefRow title="接收子网路由" sub="--accept-routes" checked={p.accept_routes} busy={busy === 'set-routes'} onChange={(v) => set('routes', { accept_routes: v })} />
              <PrefRow title="使用 Tailnet DNS（MagicDNS）" sub="--accept-dns" checked={p.accept_dns} busy={busy === 'set-dns'} onChange={(v) => set('dns', { accept_dns: v })} />
              <PrefRow title="作为出口节点" sub="需在控制服务器上批准" checked={p.advertise_exit_node} busy={busy === 'set-aexit'} onChange={(v) => set('aexit', { advertise_exit_node: v })} />
              <PrefRow title="Tailscale SSH" checked={p.ssh} busy={busy === 'set-ssh'} onChange={(v) => set('ssh', { ssh: v })} />
              <PrefRow title="屏蔽入站连接" sub="--shields-up" checked={p.shields_up} busy={busy === 'set-shields'} onChange={(v) => set('shields', { shields_up: v })} />
              <div className="space-y-1.5 py-2.5">
                <div className="text-xs font-medium text-ink">宣告子网路由</div>
                <div className="flex gap-2">
                  <input className="ui-input-sm font-mono" value={routes} placeholder="例如 192.168.1.0/24, 10.0.0.0/16" onChange={(e) => setRoutes(e.target.value)} />
                  <button
                    type="button"
                    disabled={busy === 'set-adv'}
                    onClick={() => set('adv', { advertise_routes: routes.split(/[,，\s]+/).filter(Boolean) })}
                    className="ui-btn h-[30px] shrink-0"
                  >
                    保存
                  </button>
                </div>
              </div>
            </>
          ) : (
            <div className="py-4 text-xs text-muted">无法读取设置：{st.prefs_error}</div>
          )}
          </div>
        </Card>

        <div className="space-y-4">
          {!st.remote && <ServiceLinkCard services={services} />}
          <Card
            title="网络诊断"
            description="检测 UDP、NAT 类型与各 DERP 中继延迟"
            actions={
              <button
                type="button"
                disabled={netBusy}
                onClick={async () => {
                  setNetBusy(true)
                  try {
                    setNet(await api(`${BASE}/netcheck`))
                  } catch (e: any) {
                    setNet({ error: e.message })
                  } finally {
                    setNetBusy(false)
                  }
                }}
                className="ui-btn"
              >
                {netBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Activity className="h-3.5 w-3.5" />} 运行 netcheck
              </button>
            }
          >
            {!net && <div className="text-[13px] text-muted">尚未运行。</div>}
            {net?.error && <div className="text-[13px] text-tone-error">{net.error}</div>}
            {net && !net.error && (
              <div className="space-y-4">
                <div className="flex flex-wrap gap-1.5">
                  {[
                    ['UDP', net.UDP],
                    ['IPv4', net.IPv4],
                    ['IPv6', net.IPv6],
                  ].map(([k, v]) => (
                    <Pill key={k as string} tone={v ? 'ok' : 'neutral'} dot>
                      {k as string}
                    </Pill>
                  ))}
                  <Pill tone="info">最近 DERP {net.PreferredDERP ?? '—'}</Pill>
                  {net.MappingVariesByDestIP && <Pill tone="warn">对称 NAT，直连困难</Pill>}
                </div>
                <div className="space-y-2">
                  {(() => {
                    const rows = Object.entries(net.RegionLatency || {})
                      .sort((a: any, b: any) => a[1] - b[1])
                      .slice(0, 6) as [string, number][]
                    const worst = Math.max(1, ...rows.map(([, ns]) => ns))
                    return rows.map(([r, ns]) => (
                      <div key={r} className="grid grid-cols-[64px_1fr_56px] items-center gap-3 text-[12px]">
                        <span className="font-mono text-body">{r}</span>
                        <div className="h-1.5 overflow-hidden rounded-full bg-surface-sunken">
                          <div className="h-full rounded-full bg-primary/70" style={{ width: `${Math.max(4, (ns / worst) * 100)}%` }} />
                        </div>
                        <span className="text-right font-mono tabular-nums text-muted">{Math.round(ns / 1e6)}ms</span>
                      </div>
                    ))
                  })()}
                </div>
              </div>
            )}
          </Card>
        </div>
      </div>
    </Page>
  )
}

function PeersTab({ st, busy, run }: { st: Status; busy: string; run: RunFn }) {
  const { openTerminal, notify } = useShell()
  const [pingOut, setPingOut] = useState<{ peer: string; text: string } | null>(null)
  const terminal = async (id: string) => {
    try {
      const h = (await api<Host[]>('/api/hosts')).find((x) => x.id === id)
      if (h) openTerminal(h)
      else notify('找不到关联的机器', true)
    } catch (e: any) {
      notify(e.message, true)
    }
  }
  const adopt = (p: Peer) =>
    openDeployHost({
      kind: 'create',
      input: {
        name: p.host_name,
        host: p.ips.find((ip) => !ip.includes(':')) || p.ips[0] || p.dns_name.replace(/\.$/, ''),
        username: /mac|darwin|ios/i.test(p.os) ? '' : 'root',
        // Tailscale runs on a managed host, not necessarily on this machine: reach nodes through it.
        jump_host_id: st.remote ? st.target_host_id || '' : '',
      },
    })
  return (
    <Page>
      <PageHeader title="节点" description="Tailnet 中的设备，在线状态、连接方式与流量。" meta={<><span><span className="font-medium text-ink">{st.peers.filter((x) => x.online).length}</span> 在线</span><span>共 {st.peers.length} 个</span></>} />
      {pingOut && (
        <pre className="max-h-40 overflow-auto rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[12px] text-body">
          {pingOut.peer}:{'\n'}
          {pingOut.text}
        </pre>
      )}
      <div className="ui-card overflow-x-auto">
        <table className="ui-table min-w-[760px]">
          <thead>
            <tr>
              <th>节点</th>
              <th>地址</th>
              <th>连接</th>
              <th className="text-right">流量</th>
              <th className="w-px" />
            </tr>
          </thead>
          <tbody>
            {st.peers.map((p) => (
              <tr key={p.id}>
                <td>
                  <div className="flex items-center gap-2">
                    <StatusDot tone={p.online ? 'ok' : 'neutral'} />
                    <span className="font-medium text-ink">{p.host_name}</span>
                    <span className="text-[11px] text-muted">{p.os}</span>
                    {p.exit_node && <Pill tone="info">当前出口</Pill>}
                    {p.exit_node_option && !p.exit_node && <Tag>可作出口</Tag>}
                    {p.deploy_host_id && (
                      <Tag title="已在 部署 · 机器 中纳管">
                        <Server className="h-3 w-3" /> {p.deploy_host_name}
                      </Tag>
                    )}
                  </div>
                  <div className="ml-4 truncate text-[11px] text-muted">{p.dns_name}</div>
                  {p.routes.length > 0 && (
                    <div className="ml-4 flex items-center gap-1 text-[11px] text-muted">
                      <Route className="h-3 w-3" /> {p.routes.join(', ')}
                    </div>
                  )}
                </td>
                <td className="font-mono text-[12px] text-body">{p.ips[0]}</td>
                <td className="text-[12px] text-muted">
                  {!p.online ? `最后在线 ${formatTime(p.last_seen)}` : p.active ? (p.direct ? '直连' : `中继 ${p.relay || ''}`) : '空闲'}
                </td>
                <td className="whitespace-nowrap text-right font-mono text-[12px] text-muted">
                  ↑{formatBytes(p.tx_bytes)} ↓{formatBytes(p.rx_bytes)}
                </td>
                <td>
                  <div className="flex justify-end gap-1">
                    {p.deploy_host_id ? (
                      <>
                        <button type="button" onClick={() => terminal(p.deploy_host_id!)} className="ui-icon-btn h-7 w-7" title="Web 终端" aria-label="Web 终端">
                          <Terminal className="h-3.5 w-3.5" />
                        </button>
                        <button type="button" onClick={() => openDeployHost({ kind: 'show', query: p.deploy_host_name || '' })} className="ui-btn ui-btn-ghost h-7 whitespace-nowrap px-2 text-[12px]" title="在 部署 · 机器 中查看">
                          机器
                        </button>
                      </>
                    ) : (
                      <button type="button" onClick={() => adopt(p)} className="ui-btn ui-btn-ghost h-7 whitespace-nowrap px-2 text-[12px]" title="添加到 部署 · 机器，之后可用 Web 终端、部署与初始化">
                        纳管
                      </button>
                    )}
                    <button
                      type="button"
                      disabled={!p.online || busy === 'ping-' + p.id}
                      onClick={async () => {
                        const out = await run('ping-' + p.id, '/ping', { peer: p.ips[0] || p.host_name })
                        if (out !== null) setPingOut({ peer: p.host_name, text: out })
                      }}
                      className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]"
                    >
                      {busy === 'ping-' + p.id ? <Loader2 className="h-3 w-3 animate-spin" /> : 'Ping'}
                    </button>
                    {p.exit_node_option && (
                      <button
                        type="button"
                        disabled={busy === 'set-exit'}
                        onClick={() => run('set-exit', '/set', { exit_node: p.exit_node ? '' : p.ips[0] })}
                        className="ui-btn h-7 whitespace-nowrap px-2 text-[12px]"
                      >
                        {p.exit_node ? '停用出口' : '设为出口'}
                      </button>
                    )}
                  </div>
                </td>
              </tr>
            ))}
            {st.peers.length === 0 && (
              <tr>
                <td colSpan={5} className="px-4 py-8 text-center text-muted">
                  Tailnet 中还没有其他节点
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </Page>
  )
}

/** Pending interactive login: the link, and for Headscale the register command to run on the server. */
function PendingLogin({ st }: { st: Status }) {
  const { notify, confirm } = useShell()
  const [hosts, setHosts] = useState<{ id: string; name: string; host: string }[]>([])
  const [target, setTarget] = useState(st.headscale_host || '')
  useEffect(() => setTarget(st.headscale_host || ''), [st.headscale_host])
  const [approving, setApproving] = useState(false)
  useEffect(() => {
    if (!st.register_key) return
    api<{ id: string; name: string; host: string }[]>('/api/hosts')
      .then((h) => setHosts(h || []))
      .catch(() => setHosts([]))
  }, [st.register_key])
  const saved = st.headscale_user || ''
  const [user, setUser] = useState(saved || st.login_name || '')
  useEffect(() => setUser(saved || st.login_name || ''), [saved, st.login_name])
  const [saving, setSaving] = useState(false)
  const valid = /^[A-Za-z0-9][A-Za-z0-9._@+-]{0,62}$/.test(user)
  const command = st.register_key ? `headscale nodes register --key ${st.register_key} --user ${valid ? user : '<用户名>'}` : ''

  const save = async () => {
    if (user === saved || (user && !valid)) return
    setSaving(true)
    try {
      await api(`${BASE}/headscale-user`, { method: 'POST', body: JSON.stringify({ user }) })
      notify(user ? `已保存 Headscale 用户 ${user}` : '已清除 Headscale 用户')
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setSaving(false)
    }
  }

  const approve = async (createUser = false) => {
    setApproving(true)
    try {
      const r = await api<{ ok: boolean; need_create?: boolean; message?: string }>(`${BASE}/approve`, {
        method: 'POST',
        body: JSON.stringify({ target, user, create_user: createUser }),
      })
      if (r.need_create) {
        confirm({
          title: '创建 Headscale 用户',
          description: `${r.message}。是否在该服务器上创建用户 ${user} 并批准此设备？`,
          confirmLabel: '创建并批准',
          onConfirm: () => {
            approve(true)
          },
        })
        return
      }
      notify(r.message || '已批准')
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setApproving(false)
    }
  }

  return (
    <div className="space-y-3 rounded-lg border border-hairline border-l-[3px] border-l-tone-warn bg-canvas p-4 text-xs text-body shadow-xs">
      <div className="flex items-center justify-between gap-3">
        <div className="min-w-0">
          <div className="font-medium">{command ? '等待 Headscale 管理员批准登录' : '等待在浏览器中完成登录授权'}</div>
          <div className="mt-0.5 break-all font-mono text-[12px] opacity-80">{st.auth_url}</div>
        </div>
        <a href={st.auth_url} target="_blank" rel="noopener noreferrer" className="ui-btn ui-btn-primary shrink-0">
          <Link2 className="h-3.5 w-3.5" /> 打开登录链接
        </a>
      </div>
      {command && (
        <div className="space-y-2 border-t border-hairline-soft pt-3">
          <div className="flex flex-wrap items-end gap-2">
            <div>
              <label className="ui-label">Headscale 用户</label>
              <input
                className="ui-input w-56 font-mono"
                value={user}
                placeholder="例如 default"
                onChange={(e) => setUser(e.target.value.trim())}
                onBlur={save}
                onKeyDown={(e) => e.key === 'Enter' && save()}
              />
            </div>
            {saving && <Loader2 className="mb-2 h-3.5 w-3.5 animate-spin text-muted" />}
            {user && !valid && <span className="mb-2 text-[12px] text-tone-error">用户名只能包含字母、数字以及 . _ @ + -</span>}
          </div>
          <div className="flex flex-wrap items-end gap-2">
            <div>
              <label className="ui-label">Headscale 所在机器</label>
              <select className="ui-select w-72" value={target} onChange={(e) => setTarget(e.target.value)}>
                <option value="">请选择…</option>
                <option value="local">本机（运行 Dashbord 的机器）</option>
                {hosts.map((h) => (
                  <option key={h.id} value={`host:${h.id}`}>
                    {h.name}（{h.host}）
                  </option>
                ))}
              </select>
            </div>
            <button type="button" disabled={!target || !valid || approving} onClick={() => approve()} className="ui-btn ui-btn-primary">
              {approving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <ShieldCheck className="h-3.5 w-3.5" />}
              {approving ? '批准中…' : '直接批准'}
            </button>
          </div>
          <Snippet label="或在 Headscale 服务器上手动执行（批准后此页自动刷新为已连接）" text={command} copyMsg="已复制注册命令" />
          <div className="text-[12px] text-muted">
            不确定用户名可先执行 <code className="font-mono">headscale users list</code>；用户不存在时用 <code className="font-mono">headscale users create &lt;用户名&gt;</code> 创建
          </div>
        </div>
      )}
    </div>
  )
}

function LoginTab({ st, busy, run }: { st: Status; busy: string; run: RunFn }) {
  const { confirm } = useShell()
  const [server, setServer] = useState(st.prefs?.control_url && !st.prefs.control_url.includes('controlplane.tailscale.com') ? st.prefs.control_url : '')
  const [authKey, setAuthKey] = useState('')
  const [hostname, setHostname] = useState('')
  const [acceptRoutes, setAcceptRoutes] = useState(true)
  const [accounts, setAccounts] = useState<any[] | null>(null)
  const [accErr, setAccErr] = useState('')

  const loadAccounts = useCallback(async () => {
    try {
      const r = await api<{ accounts: any[] }>(`${BASE}/accounts`)
      setAccounts(r.accounts)
      setAccErr('')
    } catch (e: any) {
      setAccErr(e.message)
    }
  }, [])
  useEffect(() => {
    loadAccounts()
  }, [loadAccounts, st.tailnet])

  return (
    <Page>
      <PageHeader
        title="账号与登录"
        description="登录到 Tailscale 或自建 Headscale 控制服务器，并在已保存的账号间切换。"
        meta={
          <>
            {st.login_name && <span>当前账号 <span className="font-mono text-ink">{st.login_name}</span></span>}
            {st.current_user && !st.remote && <span>本机用户 <span className="font-mono text-ink">{st.current_user}</span></span>}
            {st.headscale_user && <span>Headscale 用户 <span className="font-mono text-ink">{st.headscale_user}</span></span>}
          </>
        }
      />

      {st.auth_url && <PendingLogin st={st} />}

      <div className="grid gap-4 lg:grid-cols-2">
        <form
          className="ui-card space-y-3 p-4 text-xs"
          onSubmit={async (e) => {
            e.preventDefault()
            const ok = await run('login', '/login', { login_server: server, auth_key: authKey, hostname, accept_routes: acceptRoutes })
            if (ok !== null) setAuthKey('')
          }}
        >
          <div className="flex items-center gap-1.5 font-semibold text-ink">
            <LogIn className="h-3.5 w-3.5 text-tone-info" /> 登录 / 加入 Tailnet
          </div>
          <div>
            <label className="ui-label">控制服务器</label>
            <input className="ui-input" list="ts-login-servers" value={server} placeholder="留空使用 Tailscale 官方；Headscale 填 https://hs.example.com" onChange={(e) => setServer(e.target.value)} />
            <datalist id="ts-login-servers">
              {st.login_servers.map((s) => (
                <option key={s} value={s} />
              ))}
            </datalist>
            {st.login_servers.length > 0 && (
              <div className="mt-1.5 flex flex-wrap gap-1.5">
                {st.login_servers.map((s) => (
                  <button key={s} type="button" onClick={() => setServer(s)} className="rounded bg-surface-strong px-1.5 py-0.5 font-mono text-[11px] text-body hover:bg-surface-strong">
                    {s}
                  </button>
                ))}
              </div>
            )}
          </div>
          <div>
            <label className="ui-label">预授权密钥（可选）</label>
            <input className="ui-input font-mono" type="password" autoComplete="off" value={authKey} placeholder="留空则生成浏览器登录链接" onChange={(e) => setAuthKey(e.target.value)} />
            <div className="mt-1 text-[12px] text-muted">本机执行时密钥经临时文件传递，不会出现在进程列表中</div>
          </div>
          <div>
            <label className="ui-label">主机名（可选）</label>
            <input className="ui-input" value={hostname} placeholder={st.self?.host_name || ''} onChange={(e) => setHostname(e.target.value)} />
          </div>
          <label className="flex items-center gap-2 text-body">
            <input type="checkbox" className="" checked={acceptRoutes} onChange={(e) => setAcceptRoutes(e.target.checked)} /> 接收子网路由
          </label>
          <div className="flex justify-end">
            <button type="submit" disabled={busy === 'login'} className="ui-btn ui-btn-primary">
              {busy === 'login' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {authKey ? '使用密钥登录' : '获取登录链接'}
            </button>
          </div>
        </form>

        <div className="ui-card space-y-3 p-4 text-xs">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-1.5 font-semibold text-ink">
              <Users className="h-3.5 w-3.5 text-tone-info" /> 已登录账号
            </div>
            <button type="button" onClick={loadAccounts} className="rounded p-1 text-muted hover:bg-surface-strong">
              <RefreshCw className="h-3.5 w-3.5" />
            </button>
          </div>
          {accErr && <div className="text-[12px] text-muted">{accErr}</div>}
          {accounts?.map((a) => {
            const id = String(a.ID ?? a.id ?? '')
            const name = a.Name || a.Nickname || a.Tailnet || id
            const selected = !!(a.Selected ?? a.selected)
            return (
              <div key={id} className="flex items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface px-3 py-2">
                <div className="min-w-0">
                  <div className="truncate font-medium text-ink">{name}</div>
                  <div className="truncate text-[11px] text-muted">{a.Account || a.Tailnet || ''}</div>
                </div>
                {selected ? (
                  <span className="rounded-full bg-tone-ok-soft px-2 py-0.5 text-[11px] text-tone-ok">当前</span>
                ) : (
                  <button type="button" disabled={busy === 'switch'} onClick={() => run('switch', '/switch', { id })} className="rounded px-2 py-1 text-[12px] text-tone-info hover:bg-tone-info-soft">
                    切换
                  </button>
                )}
              </div>
            )
          })}
          {st.backend_state !== 'NeedsLogin' && (
            <button
              type="button"
              disabled={busy === 'logout'}
              onClick={() =>
                confirm({
                  title: '登出当前账号',
                  description: '登出后该设备会从当前 Tailnet 移除，需要重新登录或使用新的预授权密钥加入。',
                  confirmLabel: '登出',
                  danger: true,
                  onConfirm: () => {
                    run('logout', '/logout')
                  },
                })
              }
              className="inline-flex items-center gap-1 text-[12px] text-tone-error hover:underline"
            >
              <LogOut className="h-3 w-3" /> 登出当前账号
            </button>
          )}
          <div className="flex items-start gap-1.5 border-t border-hairline-soft pt-3 text-[12px] text-muted">
            <Network className="mt-0.5 h-3 w-3 shrink-0" />
            在「项目 · 机器」中一键安装 Headscale 后，服务器地址会自动加入上面的常用控制服务器
          </div>
        </div>
      </div>
    </Page>
  )
}
