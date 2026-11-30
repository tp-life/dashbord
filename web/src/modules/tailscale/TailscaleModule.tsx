import { useCallback, useEffect, useMemo, useState } from 'react'
import { Activity, Globe2, KeyRound, LayoutDashboard, Link2, Loader2, LogIn, LogOut, Network, Power, RefreshCw, Route, ShieldCheck, Users } from 'lucide-react'
import { api, formatBytes, formatTime } from '../../api'
import { ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { useRegisterCommands, useShell, type CommandItem } from '../../shell/context'
import { ConnectorStateBanner, ServiceLinkCard, useConnectorSpec, useModuleTab } from '../connectorKit'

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
}

type Tab = 'overview' | 'peers' | 'login'
const TABS: readonly Tab[] = ['overview', 'peers', 'login']

const STATE_LABEL: Record<string, { label: string; cls: string }> = {
  Running: { label: '已连接', cls: 'bg-emerald-500/15 text-emerald-300' },
  Stopped: { label: '已断开', cls: 'bg-slate-800 text-slate-300' },
  NeedsLogin: { label: '需要登录', cls: 'bg-amber-500/15 text-amber-300' },
  NeedsMachineAuth: { label: '等待管理员批准', cls: 'bg-amber-500/15 text-amber-300' },
  Starting: { label: '连接中', cls: 'bg-sky-500/15 text-sky-300' },
  NoState: { label: '未初始化', cls: 'bg-slate-800 text-slate-400' },
}

/** Tailscale connector module (CLI-based). */
export function TailscaleModule({ active }: { active: boolean }) {
  const { notify, confirm } = useShell()
  const [tab, setTab] = useModuleTab<Tab>('tailscale', TABS, 'overview', active)
  const [st, setSt] = useState<Status | null>(null)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState('')
  const { services } = useConnectorSpec('tailscale')

  const refresh = useCallback(async () => {
    try {
      setSt(await api<Status>(`${BASE}/status`))
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [])

  useEffect(() => {
    if (!active) return
    refresh()
    const t = setInterval(refresh, st?.backend_state === 'NeedsLogin' || st?.backend_state === 'Starting' ? 2500 : 8000)
    return () => clearInterval(t)
  }, [active, refresh, st?.backend_state])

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
    { id: 'overview', label: '概览', icon: LayoutDashboard },
    { id: 'peers', label: '节点', icon: Users, badge: st?.peers.filter((p) => p.online).length },
    { id: 'login', label: '账号与登录', icon: KeyRound, alert: st?.backend_state === 'NeedsLogin', badge: st?.backend_state === 'NeedsLogin' ? 1 : undefined },
  ]
  const running = st?.backend_state === 'Running'

  return (
    <ShellLayout
      nav={<SidebarNav items={nav} active={tab} onSelect={setTab} />}
      actions={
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
            className={`flex h-9 w-full items-center justify-center gap-2 rounded-lg text-xs font-semibold shadow-sm disabled:opacity-60 ${
              running ? 'border border-hairline bg-canvas text-ink hover:bg-surface-strong' : 'bg-primary text-on-primary hover:opacity-90'
            }`}
          >
            {busy === 'up' || busy === 'down' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Power className="h-4 w-4" />}
            {running ? '断开' : '连接'}
          </button>
        )
      }
      footer={<span>{st ? `${st.where} · tailscale ${st.version}` : 'Tailscale'}</span>}
    >
      <ConnectorStateBanner id="tailscale" />
      {err && !st && <div className="rounded-xl border border-rose-500/30 bg-rose-500/5 p-4 text-xs text-rose-200">{err}</div>}
      {!st && !err && <Loader2 className="h-5 w-5 animate-spin text-slate-500" />}
      {st && <OperatorBanner st={st} busy={busy} run={run} />}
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
    <div className="mb-4 flex items-start justify-between gap-3 rounded-xl border border-violet-500/30 bg-violet-500/5 p-3.5 text-xs text-violet-200">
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
        className="inline-flex shrink-0 items-center gap-1 rounded-lg bg-indigo-600 px-3 py-1.5 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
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
      className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full transition disabled:opacity-50 ${checked ? 'bg-indigo-600' : 'bg-[#d1d5db]'}`}
    >
      <span className={`inline-block h-4 w-4 rounded-full bg-white shadow-sm transition ${checked ? 'translate-x-4' : 'translate-x-0.5'}`} />
    </button>
  )
}

function PrefRow({ title, sub, checked, busy, onChange }: { title: string; sub?: string; checked: boolean; busy: boolean; onChange: (v: boolean) => void }) {
  return (
    <div className="flex items-center justify-between gap-3 py-2.5">
      <div>
        <div className="text-xs font-medium text-slate-200">{title}</div>
        {sub && <div className="text-[12px] text-slate-500">{sub}</div>}
      </div>
      <Toggle checked={checked} busy={busy} onChange={onChange} />
    </div>
  )
}

function OverviewTab({ st, busy, run, services, onRefresh }: { st: Status; busy: string; run: RunFn; services: any[]; onRefresh: () => void }) {
  const p = st.prefs
  const state = STATE_LABEL[st.backend_state] || { label: st.backend_state, cls: 'bg-slate-800 text-slate-300' }
  const exitPeer = st.peers.find((x) => x.exit_node)
  const [routes, setRoutes] = useState((p?.advertise_routes || []).join(', '))
  useEffect(() => setRoutes((p?.advertise_routes || []).join(', ')), [p?.advertise_routes?.join(',')])
  const [net, setNet] = useState<any>(null)
  const [netBusy, setNetBusy] = useState(false)
  const set = (key: string, body: any) => run('set-' + key, '/set', body)

  return (
    <div className="space-y-5">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="flex items-center gap-2 text-lg font-semibold text-slate-100">
            Tailscale <span className={`rounded-full px-2 py-0.5 text-[12px] font-medium ${state.cls}`}>{state.label}</span>
          </h1>
          <div className="text-xs text-slate-500">
            {st.where}
            {st.tailnet && ` · ${st.tailnet}`}
            {p?.control_url && ` · ${p.control_url}`}
          </div>
        </div>
        <button type="button" onClick={onRefresh} className="rounded-lg p-2 text-slate-400 hover:bg-slate-800 hover:text-slate-100" title="刷新">
          <RefreshCw className="h-4 w-4" />
        </button>
      </div>

      {st.health && st.health.length > 0 && (
        <div className="rounded-xl border border-amber-500/30 bg-amber-500/5 p-3 text-xs text-amber-200">
          {st.health.map((h, i) => (
            <div key={i}>• {h}</div>
          ))}
        </div>
      )}

      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <Stat label="本机地址" value={st.ips[0] || '—'} sub={st.ips[1]} />
        <Stat label="MagicDNS" value={st.self?.dns_name || '—'} />
        <Stat label="在线节点" value={`${st.peers.filter((x) => x.online).length} / ${st.peers.length}`} />
        <Stat label="出口节点" value={exitPeer ? exitPeer.host_name : '未使用'} />
      </div>

      <div className="grid gap-4 lg:grid-cols-2">
        <div className="ui-card divide-y divide-slate-800 px-4 py-1">
          {p ? (
            <>
              <div className="flex items-center justify-between gap-3 py-2.5">
                <div>
                  <div className="text-xs font-medium text-slate-200">出口节点</div>
                  <div className="text-[12px] text-slate-500">所有流量经所选节点出网</div>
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
                <div className="text-xs font-medium text-slate-200">宣告子网路由</div>
                <div className="flex gap-2">
                  <input className="ui-input-sm font-mono" value={routes} placeholder="例如 192.168.1.0/24, 10.0.0.0/16" onChange={(e) => setRoutes(e.target.value)} />
                  <button
                    type="button"
                    disabled={busy === 'set-adv'}
                    onClick={() => set('adv', { advertise_routes: routes.split(/[,，\s]+/).filter(Boolean) })}
                    className="shrink-0 rounded-lg border border-slate-700 px-3 text-[12px] text-slate-300 hover:bg-slate-800 disabled:opacity-50"
                  >
                    保存
                  </button>
                </div>
              </div>
            </>
          ) : (
            <div className="py-4 text-xs text-slate-500">无法读取设置：{st.prefs_error}</div>
          )}
        </div>

        <div className="space-y-4">
          {!st.remote && <ServiceLinkCard services={services} />}
          <div className="ui-card space-y-2 p-4 text-xs">
            <div className="flex items-center justify-between">
              <div className="flex items-center gap-1.5 font-semibold text-slate-200">
                <Activity className="h-3.5 w-3.5 text-violet-400" /> 网络诊断
              </div>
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
                className="inline-flex items-center gap-1 rounded-lg border border-slate-700 px-2.5 py-1 text-[12px] text-slate-300 hover:bg-slate-800 disabled:opacity-50"
              >
                {netBusy && <Loader2 className="h-3 w-3 animate-spin" />} netcheck
              </button>
            </div>
            {net?.error && <div className="text-rose-300">{net.error}</div>}
            {net && !net.error && (
              <div className="space-y-1 text-[12px]">
                <div className="text-slate-400">
                  UDP {net.UDP ? '✓' : '✗'} · IPv4 {net.IPv4 ? '✓' : '✗'} · IPv6 {net.IPv6 ? '✓' : '✗'} · 最近 DERP：{net.PreferredDERP ?? '—'}
                  {net.MappingVariesByDestIP && ' · 对称 NAT（直连困难）'}
                </div>
                <div className="flex flex-wrap gap-1.5">
                  {Object.entries(net.RegionLatency || {})
                    .sort((a: any, b: any) => a[1] - b[1])
                    .slice(0, 8)
                    .map(([r, ns]: any) => (
                      <span key={r} className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-slate-300">
                        {r}: {Math.round(ns / 1e6)}ms
                      </span>
                    ))}
                </div>
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  )
}

function Stat({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="ui-card p-3.5">
      <div className="text-[12px] text-slate-500">{label}</div>
      <div className="mt-1 truncate font-mono text-sm font-semibold text-slate-100">{value}</div>
      {sub && <div className="truncate font-mono text-[11px] text-slate-500">{sub}</div>}
    </div>
  )
}

function PeersTab({ st, busy, run }: { st: Status; busy: string; run: RunFn }) {
  const [pingOut, setPingOut] = useState<{ peer: string; text: string } | null>(null)
  return (
    <div className="space-y-4">
      <h1 className="text-lg font-semibold text-slate-100">节点</h1>
      {pingOut && (
        <pre className="max-h-40 overflow-auto rounded-xl border border-slate-800 bg-slate-950 p-3 font-mono text-[12px] text-slate-300">
          {pingOut.peer}:{'\n'}
          {pingOut.text}
        </pre>
      )}
      <div className="ui-card overflow-hidden">
        <table className="w-full text-xs">
          <thead className="bg-slate-950/60 text-[12px] text-slate-500">
            <tr>
              <th className="px-4 py-2 text-left font-medium">节点</th>
              <th className="px-4 py-2 text-left font-medium">地址</th>
              <th className="px-4 py-2 text-left font-medium">连接</th>
              <th className="px-4 py-2 text-right font-medium">流量</th>
              <th className="px-4 py-2 text-right font-medium" />
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-800">
            {st.peers.map((p) => (
              <tr key={p.id} className="hover:bg-slate-800/30">
                <td className="px-4 py-2">
                  <div className="flex items-center gap-2">
                    <span className={`h-2 w-2 shrink-0 rounded-full ${p.online ? 'bg-emerald-400' : 'bg-slate-600'}`} />
                    <span className="font-medium text-slate-200">{p.host_name}</span>
                    <span className="text-[11px] text-slate-500">{p.os}</span>
                    {p.exit_node && <span className="rounded bg-violet-500/20 px-1 text-[11px] text-violet-300">出口</span>}
                    {p.exit_node_option && !p.exit_node && <span className="rounded bg-slate-800 px-1 text-[11px] text-slate-400">可作出口</span>}
                  </div>
                  <div className="ml-4 truncate text-[11px] text-slate-500">{p.dns_name}</div>
                  {p.routes.length > 0 && (
                    <div className="ml-4 flex items-center gap-1 text-[11px] text-slate-500">
                      <Route className="h-3 w-3" /> {p.routes.join(', ')}
                    </div>
                  )}
                </td>
                <td className="px-4 py-2 font-mono text-[12px] text-slate-400">{p.ips[0]}</td>
                <td className="px-4 py-2 text-[12px] text-slate-400">
                  {!p.online ? `最后在线 ${formatTime(p.last_seen)}` : p.active ? (p.direct ? '直连' : `中继 ${p.relay || ''}`) : '空闲'}
                </td>
                <td className="px-4 py-2 text-right font-mono text-[12px] text-slate-500">
                  ↑{formatBytes(p.tx_bytes)} ↓{formatBytes(p.rx_bytes)}
                </td>
                <td className="px-4 py-2 text-right">
                  <div className="flex justify-end gap-1">
                    <button
                      type="button"
                      disabled={!p.online || busy === 'ping-' + p.id}
                      onClick={async () => {
                        const out = await run('ping-' + p.id, '/ping', { peer: p.ips[0] || p.host_name })
                        if (out !== null) setPingOut({ peer: p.host_name, text: out })
                      }}
                      className="rounded px-2 py-1 text-[12px] text-slate-400 hover:bg-slate-800 hover:text-slate-200 disabled:opacity-40"
                    >
                      {busy === 'ping-' + p.id ? <Loader2 className="h-3 w-3 animate-spin" /> : 'Ping'}
                    </button>
                    {p.exit_node_option && (
                      <button
                        type="button"
                        disabled={busy === 'set-exit'}
                        onClick={() => run('set-exit', '/set', { exit_node: p.exit_node ? '' : p.ips[0] })}
                        className="rounded px-2 py-1 text-[12px] text-violet-300 hover:bg-violet-500/10"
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
                <td colSpan={5} className="px-4 py-8 text-center text-slate-500">
                  Tailnet 中还没有其他节点
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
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
    <div className="space-y-5">
      <h1 className="text-lg font-semibold text-slate-100">账号与登录</h1>

      {st.auth_url && (
        <div className="flex items-center justify-between gap-3 rounded-xl border border-amber-500/30 bg-amber-500/5 p-4 text-xs text-amber-200">
          <div>
            <div className="font-medium">等待在浏览器中完成登录授权</div>
            <div className="mt-0.5 break-all font-mono text-[12px] opacity-80">{st.auth_url}</div>
          </div>
          <a href={st.auth_url} target="_blank" rel="noopener noreferrer" className="inline-flex shrink-0 items-center gap-1 rounded-lg bg-amber-500 px-3 py-1.5 font-medium text-black hover:bg-amber-400">
            <Link2 className="h-3.5 w-3.5" /> 打开登录链接
          </a>
        </div>
      )}

      <div className="grid gap-4 lg:grid-cols-2">
        <form
          className="ui-card space-y-3 p-4 text-xs"
          onSubmit={async (e) => {
            e.preventDefault()
            const ok = await run('login', '/login', { login_server: server, auth_key: authKey, hostname, accept_routes: acceptRoutes })
            if (ok !== null) setAuthKey('')
          }}
        >
          <div className="flex items-center gap-1.5 font-semibold text-slate-200">
            <LogIn className="h-3.5 w-3.5 text-violet-400" /> 登录 / 加入 Tailnet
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
                  <button key={s} type="button" onClick={() => setServer(s)} className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[11px] text-slate-300 hover:bg-slate-700">
                    {s}
                  </button>
                ))}
              </div>
            )}
          </div>
          <div>
            <label className="ui-label">预授权密钥（可选）</label>
            <input className="ui-input font-mono" type="password" autoComplete="off" value={authKey} placeholder="留空则生成浏览器登录链接" onChange={(e) => setAuthKey(e.target.value)} />
            <div className="mt-1 text-[12px] text-slate-500">本机执行时密钥经临时文件传递，不会出现在进程列表中</div>
          </div>
          <div>
            <label className="ui-label">主机名（可选）</label>
            <input className="ui-input" value={hostname} placeholder={st.self?.host_name || ''} onChange={(e) => setHostname(e.target.value)} />
          </div>
          <label className="flex items-center gap-2 text-slate-300">
            <input type="checkbox" className="accent-violet-500" checked={acceptRoutes} onChange={(e) => setAcceptRoutes(e.target.checked)} /> 接收子网路由
          </label>
          <div className="flex justify-end">
            <button type="submit" disabled={busy === 'login'} className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-indigo-600 px-4 font-medium text-white hover:bg-indigo-500 disabled:opacity-50">
              {busy === 'login' && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {authKey ? '使用密钥登录' : '获取登录链接'}
            </button>
          </div>
        </form>

        <div className="ui-card space-y-3 p-4 text-xs">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-1.5 font-semibold text-slate-200">
              <Users className="h-3.5 w-3.5 text-violet-400" /> 已登录账号
            </div>
            <button type="button" onClick={loadAccounts} className="rounded p-1 text-slate-400 hover:bg-slate-800">
              <RefreshCw className="h-3.5 w-3.5" />
            </button>
          </div>
          {accErr && <div className="text-[12px] text-slate-500">{accErr}</div>}
          {accounts?.map((a) => {
            const id = String(a.ID ?? a.id ?? '')
            const name = a.Name || a.Nickname || a.Tailnet || id
            const selected = !!(a.Selected ?? a.selected)
            return (
              <div key={id} className="flex items-center justify-between gap-2 rounded-lg border border-slate-800 bg-slate-950/50 px-3 py-2">
                <div className="min-w-0">
                  <div className="truncate font-medium text-slate-200">{name}</div>
                  <div className="truncate text-[11px] text-slate-500">{a.Account || a.Tailnet || ''}</div>
                </div>
                {selected ? (
                  <span className="rounded-full bg-emerald-500/15 px-2 py-0.5 text-[11px] text-emerald-300">当前</span>
                ) : (
                  <button type="button" disabled={busy === 'switch'} onClick={() => run('switch', '/switch', { id })} className="rounded px-2 py-1 text-[12px] text-violet-300 hover:bg-violet-500/10">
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
              className="inline-flex items-center gap-1 text-[12px] text-rose-300 hover:underline"
            >
              <LogOut className="h-3 w-3" /> 登出当前账号
            </button>
          )}
          <div className="flex items-start gap-1.5 border-t border-slate-800 pt-3 text-[12px] text-slate-500">
            <Network className="mt-0.5 h-3 w-3 shrink-0" />
            在「远程部署」中一键安装 Headscale 后，服务器地址会自动加入上面的常用控制服务器
          </div>
        </div>
      </div>
    </div>
  )
}
