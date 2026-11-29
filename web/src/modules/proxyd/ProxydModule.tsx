import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Activity, ArrowDown, ArrowUp, ExternalLink, Gauge, Globe2, LayoutDashboard, Loader2, Network, RefreshCw, Settings2, Shield, Waypoints } from 'lucide-react'
import { api, formatBytes } from '../../api'
import { ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { useRegisterCommands, useShell, type CommandItem } from '../../shell/context'
import { ConnectorStateBanner, ServiceLinkCard, useConnectorSpec, useModuleTab } from '../connectorKit'

const BASE = '/api/x/proxyd'

interface Group {
  name: string
  type?: string
  nodes?: string[]
  selected?: string
  builtin?: boolean
}

interface NodeEntry {
  name: string
  type: string
  subscription: string
  delay: number
  alive: boolean
  testing?: boolean
}

interface Overview {
  mode: string
  listen: string
  mixed_port: number
  system_proxy: boolean
  tun: { enabled: boolean; active: boolean; allowed: boolean; permission?: string }
  dns_preset: string
  dns_custom: boolean
  testing: boolean
  version_check?: { current?: string; latest?: string; state?: string }
  nodes: NodeEntry[]
  groups: Group[]
  subscriptions: { name: string; enabled: boolean }[]
  manual_nodes: { index: number; name: string }[]
  tailscale_compat?: {
    enabled: boolean
    detect_enabled: boolean
    control_hosts: string[]
    detected_control_hosts: string[]
    detected_magicdns_suffixes: string[]
  }
}

type Tab = 'overview' | 'groups'
const TABS: readonly Tab[] = ['overview', 'groups']

const MODES = [
  { id: 'rule', label: '规则' },
  { id: 'global', label: '全局' },
  { id: 'direct', label: '直连' },
]
const DNS_PRESETS = [
  { id: 'off', label: '关闭' },
  { id: 'fake-ip', label: 'fake-ip' },
  { id: 'redir-host', label: 'redir-host' },
]

/** proxyd connector module: overview and the everyday switches; the full console opens separately. */
export function ProxydModule({ active }: { active: boolean }) {
  const { notify } = useShell()
  const [tab, setTab] = useModuleTab<Tab>('proxyd', TABS, 'overview', active)
  const [ov, setOv] = useState<Overview | null>(null)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState('')
  const { services } = useConnectorSpec('proxyd')

  const refresh = useCallback(async () => {
    try {
      setOv(await api<Overview>(`${BASE}/overview`))
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [])

  useEffect(() => {
    if (!active) return
    refresh()
    const t = setInterval(refresh, ov?.testing ? 2000 : 5000)
    return () => clearInterval(t)
  }, [active, refresh, ov?.testing])

  const post = useCallback(
    async (key: string, path: string, body: any, okMsg: string) => {
      setBusy(key)
      try {
        await api(`${BASE}${path}`, { method: 'POST', body: JSON.stringify(body) })
        notify(okMsg)
        await refresh()
      } catch (e: any) {
        notify(e.message, true)
      } finally {
        setBusy('')
      }
    },
    [notify, refresh],
  )

  const openConsole = useCallback(async () => {
    try {
      const r = await api<{ url: string; sso: boolean }>(`${BASE}/console`)
      window.open(r.url, '_blank', 'noopener')
      if (!r.sso) notify('当前访问方式无法使用单点登录，浏览器会要求输入 proxyd 的 api-secret')
    } catch (e: any) {
      notify(e.message, true)
    }
  }, [notify])

  const commands = useMemo<CommandItem[]>(
    () => [
      { id: 'proxyd-console', category: 'proxyd', title: '打开 proxyd 完整控制台', icon: ExternalLink, module: 'proxyd', run: openConsole },
      ...MODES.map((m) => ({
        id: 'proxyd-mode-' + m.id,
        category: 'proxyd',
        title: `代理模式切换为「${m.label}」`,
        icon: Waypoints,
        module: 'proxyd',
        run: () => post('mode', '/mode', { mode: m.id }, `已切换为${m.label}模式`),
      })),
    ],
    [openConsole, post],
  )
  useRegisterCommands('proxyd', commands)

  if (!active) return null

  const nav: NavItem<Tab>[] = [
    { id: 'overview', label: '概览', icon: LayoutDashboard },
    { id: 'groups', label: '出口与节点', icon: Network, badge: ov?.nodes.length },
  ]

  return (
    <ShellLayout
      nav={<SidebarNav items={nav} active={tab} onSelect={setTab} />}
      actions={
        <button
          type="button"
          onClick={openConsole}
          className="flex h-9 w-full items-center justify-center gap-2 rounded-lg bg-sky-600 text-xs font-semibold text-white shadow-md shadow-sky-600/20 hover:bg-sky-500"
        >
          <ExternalLink className="h-4 w-4" /> 完整控制台
        </button>
      }
      footer={ov?.version_check?.current ? <span>proxyd {ov.version_check.current}</span> : <span>proxyd</span>}
    >
      <ConnectorStateBanner id="proxyd" />
      {err && !ov && <div className="rounded-xl border border-rose-500/30 bg-rose-500/5 p-4 text-xs text-rose-200">{err}</div>}
      {!ov && !err && <Loader2 className="h-5 w-5 animate-spin text-slate-500" />}
      {ov && tab === 'overview' && <OverviewTab ov={ov} busy={busy} post={post} services={services} onRefresh={refresh} />}
      {ov && tab === 'groups' && <GroupsTab ov={ov} busy={busy} post={post} />}
    </ShellLayout>
  )
}

type PostFn = (key: string, path: string, body: any, okMsg: string) => Promise<void>

function Segmented({ value, options, busy, onChange }: { value: string; options: { id: string; label: string }[]; busy: boolean; onChange: (id: string) => void }) {
  return (
    <div className="inline-flex rounded-lg border border-slate-700 bg-slate-950/60 p-0.5">
      {options.map((o) => (
        <button
          key={o.id}
          type="button"
          disabled={busy}
          onClick={() => o.id !== value && onChange(o.id)}
          className={`rounded-md px-3 py-1 text-[11px] font-medium transition disabled:opacity-60 ${
            o.id === value ? 'bg-sky-600 text-white' : 'text-slate-400 hover:text-slate-200'
          }`}
        >
          {o.label}
        </button>
      ))}
    </div>
  )
}

function Toggle({ checked, busy, disabled, onChange }: { checked: boolean; busy?: boolean; disabled?: boolean; onChange: (v: boolean) => void }) {
  return (
    <button
      type="button"
      disabled={busy || disabled}
      onClick={() => onChange(!checked)}
      className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full transition disabled:opacity-50 ${checked ? 'bg-sky-600' : 'bg-slate-700'}`}
    >
      {busy ? (
        <Loader2 className="absolute left-1/2 h-3 w-3 -translate-x-1/2 animate-spin text-white" />
      ) : (
        <span className={`inline-block h-4 w-4 rounded-full bg-white transition ${checked ? 'translate-x-4' : 'translate-x-0.5'}`} />
      )}
    </button>
  )
}

function Row({ icon: Icon, title, sub, children }: { icon: any; title: string; sub?: string; children: React.ReactNode }) {
  return (
    <div className="flex items-center justify-between gap-3 py-2.5">
      <div className="flex min-w-0 items-start gap-2.5">
        <Icon className="mt-0.5 h-4 w-4 shrink-0 text-slate-400" />
        <div className="min-w-0">
          <div className="text-xs font-medium text-slate-200">{title}</div>
          {sub && <div className="text-[11px] text-slate-500">{sub}</div>}
        </div>
      </div>
      {children}
    </div>
  )
}

function OverviewTab({ ov, busy, post, services, onRefresh }: { ov: Overview; busy: string; post: PostFn; services: any[]; onRefresh: () => void }) {
  const alive = ov.nodes.filter((n) => n.alive).length
  const proxy = ov.groups.find((g) => g.builtin)
  const ts = ov.tailscale_compat
  return (
    <div className="space-y-5">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="text-lg font-bold text-white">proxyd 代理</h1>
          <div className="text-xs text-slate-500">
            混合代理端口 {ov.listen || '127.0.0.1'}:{ov.mixed_port}
          </div>
        </div>
        <button type="button" onClick={onRefresh} className="rounded-lg p-2 text-slate-400 hover:bg-slate-800 hover:text-white" title="刷新">
          <RefreshCw className="h-4 w-4" />
        </button>
      </div>

      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        <Stat label="代理模式" value={MODES.find((m) => m.id === ov.mode)?.label || ov.mode} />
        <Stat label="默认出口" value={proxy?.selected || '自动'} />
        <Stat label="可用节点" value={`${alive} / ${ov.nodes.length}`} alert={ov.nodes.length > 0 && alive === 0} />
        <Stat label="TUN" value={ov.tun.active ? '运行中' : ov.tun.enabled ? '已开启（未生效）' : '关闭'} alert={ov.tun.enabled && !ov.tun.active} />
      </div>

      <TrafficCard />

      <div className="grid gap-4 lg:grid-cols-2">
        <div className="ui-card divide-y divide-slate-800 px-4 py-1">
          <Row icon={Waypoints} title="代理模式">
            <Segmented value={ov.mode} options={MODES} busy={busy === 'mode'} onChange={(m) => post('mode', '/mode', { mode: m }, '代理模式已切换')} />
          </Row>
          <Row icon={Shield} title="TUN 透明代理" sub={!ov.tun.allowed ? ov.tun.permission || '当前权限不允许开启 TUN' : undefined}>
            <Toggle
              checked={ov.tun.enabled}
              busy={busy === 'tun'}
              disabled={!ov.tun.allowed && !ov.tun.enabled}
              onChange={(v) => post('tun', '/tun', { enabled: v }, v ? 'TUN 已开启' : 'TUN 已关闭')}
            />
          </Row>
          <Row icon={Globe2} title="系统代理">
            <Toggle checked={ov.system_proxy} busy={busy === 'sp'} onChange={(v) => post('sp', '/system-proxy', { enabled: v }, v ? '系统代理已开启' : '系统代理已关闭')} />
          </Row>
          <Row icon={Settings2} title="DNS 预设" sub={ov.dns_custom ? '配置文件中手写了 dns 段，预设暂不生效' : undefined}>
            <Segmented value={ov.dns_preset || 'off'} options={DNS_PRESETS} busy={busy === 'dns'} onChange={(p) => post('dns', '/dns-preset', { preset: p }, 'DNS 预设已更新')} />
          </Row>
        </div>

        <div className="space-y-4">
          <ServiceLinkCard services={services} />
          {ts && (
            <div className="ui-card space-y-2 p-4 text-xs">
              <div className="flex items-center justify-between">
                <div className="flex items-center gap-1.5 font-semibold text-slate-200">
                  <Network className="h-3.5 w-3.5 text-violet-400" /> Tailscale 兼容
                </div>
                <span className={`rounded-full px-2 py-0.5 text-[10px] ${ts.enabled ? 'bg-emerald-500/15 text-emerald-300' : 'bg-slate-800 text-slate-400'}`}>
                  {ts.enabled ? '已开启' : '已关闭'}
                </span>
              </div>
              <KV k="控制服务器" v={[...ts.control_hosts, ...ts.detected_control_hosts.filter((h) => !ts.control_hosts.includes(h)).map((h) => h + '（探测）')]} />
              <KV k="MagicDNS 后缀" v={ts.detected_magicdns_suffixes} />
              <div className="text-[11px] text-slate-500">在「远程部署」中安装 Headscale 后，域名会自动加入控制服务器列表</div>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

function KV({ k, v }: { k: string; v: string[] }) {
  return (
    <div className="flex gap-2">
      <span className="w-24 shrink-0 text-slate-500">{k}</span>
      <span className="min-w-0 break-all font-mono text-[11px] text-slate-300">{v.length ? v.join('、') : '—'}</span>
    </div>
  )
}

function Stat({ label, value, alert }: { label: string; value: string; alert?: boolean }) {
  return (
    <div className="ui-card p-3.5">
      <div className="text-[11px] text-slate-500">{label}</div>
      <div className={`mt-1 truncate text-sm font-semibold ${alert ? 'text-amber-300' : 'text-slate-100'}`}>{value}</div>
    </div>
  )
}

/** Live up/down rate from proxyd's NDJSON traffic stream (relayed by dashbord). */
function TrafficCard() {
  const [cur, setCur] = useState<{ up: number; down: number; upTotal?: number; downTotal?: number } | null>(null)
  const [hist, setHist] = useState<{ up: number; down: number }[]>([])
  const [err, setErr] = useState(false)
  const abortRef = useRef<AbortController | null>(null)

  useEffect(() => {
    let stopped = false
    let retry: ReturnType<typeof setTimeout> | undefined
    const run = async () => {
      const ac = new AbortController()
      abortRef.current = ac
      try {
        const res = await fetch(`${BASE}/traffic`, { signal: ac.signal })
        if (!res.ok || !res.body) throw new Error('stream')
        setErr(false)
        const reader = res.body.getReader()
        const dec = new TextDecoder()
        let buf = ''
        for (;;) {
          const { value, done } = await reader.read()
          if (done) break
          buf += dec.decode(value, { stream: true })
          let i
          while ((i = buf.indexOf('\n')) >= 0) {
            const line = buf.slice(0, i).trim()
            buf = buf.slice(i + 1)
            if (!line) continue
            try {
              const t = JSON.parse(line)
              setCur(t)
              setHist((h) => [...h.slice(-59), { up: t.up || 0, down: t.down || 0 }])
            } catch {
              // ignore partial lines
            }
          }
        }
      } catch {
        if (!ac.signal.aborted) setErr(true)
      }
      if (!stopped) retry = setTimeout(run, 3000)
    }
    run()
    return () => {
      stopped = true
      if (retry) clearTimeout(retry)
      abortRef.current?.abort()
    }
  }, [])

  const max = Math.max(1, ...hist.map((h) => Math.max(h.up, h.down)))
  const pts = (key: 'up' | 'down') => hist.map((h, i) => `${(i / 59) * 100},${30 - (h[key] / max) * 28}`).join(' ')

  return (
    <div className="ui-card p-4">
      <div className="flex items-center justify-between text-xs">
        <div className="flex items-center gap-1.5 font-semibold text-slate-200">
          <Activity className="h-3.5 w-3.5 text-sky-400" /> 实时流量
        </div>
        <div className="flex items-center gap-4 font-mono text-[11px]">
          <span className="flex items-center gap-1 text-emerald-300">
            <ArrowUp className="h-3 w-3" /> {formatBytes(cur?.up || 0)}/s
          </span>
          <span className="flex items-center gap-1 text-sky-300">
            <ArrowDown className="h-3 w-3" /> {formatBytes(cur?.down || 0)}/s
          </span>
          {cur?.downTotal !== undefined && (
            <span className="text-slate-500">
              累计 ↑{formatBytes(cur.upTotal || 0)} ↓{formatBytes(cur.downTotal || 0)}
            </span>
          )}
        </div>
      </div>
      {err ? (
        <div className="mt-3 text-[11px] text-slate-500">流量数据暂不可用，正在重连…</div>
      ) : (
        <svg viewBox="0 0 100 30" preserveAspectRatio="none" className="mt-3 h-16 w-full">
          <polyline points={pts('down')} fill="none" stroke="rgb(56 189 248)" strokeWidth="0.6" vectorEffect="non-scaling-stroke" />
          <polyline points={pts('up')} fill="none" stroke="rgb(52 211 153)" strokeWidth="0.6" vectorEffect="non-scaling-stroke" />
        </svg>
      )}
    </div>
  )
}

function GroupsTab({ ov, busy, post }: { ov: Overview; busy: string; post: PostFn }) {
  const nodeNames = ov.nodes.map((n) => n.name)
  const groupNames = ov.groups.filter((g) => !g.builtin).map((g) => g.name)
  const selectable = ov.groups.filter((g) => g.builtin || g.type === 'select')
  const delayCls = (n: NodeEntry) => (!n.alive ? 'text-rose-400' : n.delay < 300 ? 'text-emerald-300' : n.delay < 800 ? 'text-amber-300' : 'text-orange-400')

  return (
    <div className="space-y-5">
      <div className="flex items-center justify-between">
        <h1 className="text-lg font-bold text-white">出口与节点</h1>
        <button
          type="button"
          disabled={busy === 'test' || ov.testing}
          onClick={() => post('test', '/test', {}, '已开始测速')}
          className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-slate-700 px-3 text-xs text-slate-300 hover:bg-slate-800 disabled:opacity-50"
        >
          {busy === 'test' || ov.testing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Gauge className="h-3.5 w-3.5" />}
          {ov.testing ? '测速中…' : '全部测速'}
        </button>
      </div>

      <div className="ui-card divide-y divide-slate-800 px-4 py-1">
        {selectable.map((g) => {
          const options = g.builtin ? [...groupNames, ...nodeNames] : g.nodes || []
          return (
            <Row key={g.name} icon={Waypoints} title={g.builtin ? 'PROXY（默认出口）' : g.name} sub={g.builtin ? '规则模式未命中时的出口' : '手动选择分组'}>
              <select
                className="ui-select-sm max-w-xs"
                disabled={busy === 'sel-' + g.name}
                value={g.selected || ''}
                onChange={(e) => post('sel-' + g.name, `/groups/${encodeURIComponent(g.name)}/select`, { node: e.target.value }, `${g.name} 已切换到 ${e.target.value}`)}
              >
                {!g.selected && <option value="">（自动）</option>}
                {options.map((n) => (
                  <option key={n} value={n}>
                    {n}
                  </option>
                ))}
              </select>
            </Row>
          )
        })}
      </div>

      <div className="ui-card overflow-hidden">
        <table className="w-full text-xs">
          <thead className="bg-slate-950/60 text-[11px] text-slate-500">
            <tr>
              <th className="px-4 py-2 text-left font-medium">节点</th>
              <th className="px-4 py-2 text-left font-medium">协议</th>
              <th className="px-4 py-2 text-left font-medium">来源</th>
              <th className="px-4 py-2 text-right font-medium">延迟</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-800">
            {ov.nodes.map((n) => (
              <tr key={n.name} className="hover:bg-slate-800/30">
                <td className="max-w-xs truncate px-4 py-2 text-slate-200">{n.name}</td>
                <td className="px-4 py-2 font-mono text-[11px] text-slate-400">{n.type}</td>
                <td className="px-4 py-2 text-slate-500">{n.subscription || '手动'}</td>
                <td className={`px-4 py-2 text-right font-mono ${delayCls(n)}`}>{n.testing ? '…' : n.alive ? `${n.delay} ms` : '超时'}</td>
              </tr>
            ))}
            {ov.nodes.length === 0 && (
              <tr>
                <td colSpan={4} className="px-4 py-8 text-center text-slate-500">
                  暂无节点，可在完整控制台添加订阅，或在「远程部署」中一键自建节点
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </div>
  )
}
