import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, ArrowDown, ArrowUp, ArrowUpCircle, Globe2, Loader2, Network, Power, RefreshCw, Shield, Waypoints } from 'lucide-react'
import { formatBytes } from '../../api'
import { useShell } from '../../shell/context'
import { Card as KitCard, Notice, Page, PageHeader, StatGrid } from '../../ui/kit'
import { ServiceLinkCard } from '../connectorKit'
import { BASE, KV, Row, Segmented, Stat, Toggle, useProxydGet, type ActFn, type Overview } from './shared'

export const MODES = [
  { id: 'rule', label: '规则' },
  { id: 'global', label: '全局' },
  { id: 'direct', label: '直连' },
]
export const DNS_PRESETS = [
  { id: 'off', label: '关闭' },
  { id: 'fake-ip', label: 'fake-ip' },
  { id: 'redir-host', label: 'redir-host' },
]

function uptime(s?: number) {
  if (!s) return '—'
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  return d ? `${d} 天 ${h} 小时` : h ? `${h} 小时 ${m} 分` : `${m} 分钟`
}

export function OverviewPage({ ov, busy, act, services, onRefresh, active, onNavigate }: { ov: Overview; busy: string; act: ActFn; services: any[]; onRefresh: () => void; active: boolean; onNavigate: (tab: string) => void }) {
  const { confirm } = useShell()
  const { data: sys } = useProxydGet<{ uptime_seconds: number; pending_restart: boolean }>('/system/status', active, 15000)
  const alive = ov.nodes.filter((n) => n.alive).length
  const proxy = ov.groups.find((g) => g.builtin)
  const ts = ov.tailscale_compat
  const vc = ov.version_check
  const hasUpdate = vc?.state === 'available'
  const post = (key: string, path: string, body: any, msg: string) => act(key, 'POST', path, body, msg)

  const restart = () =>
    confirm({
      title: '重启 proxyd',
      description: '重启期间（数秒）所有代理连接会中断。',
      confirmLabel: '重启',
      danger: true,
      onConfirm: () => {
        act('restart', 'POST', '/restart', {}, '已请求重启 proxyd，稍后自动重连')
      },
    })

  return (
    <Page>
      <PageHeader
        title="proxyd 代理"
        meta={
          <>
            <span>
              主端口 <span className="font-mono text-body">{ov.listen || '127.0.0.1'}:{ov.mixed_port}</span>
            </span>
            <span>已运行 {uptime(sys?.uptime_seconds)}</span>
            {vc?.current && <span>版本 {vc.current}</span>}
          </>
        }
        actions={
          <>
            <button type="button" disabled={busy === 'restart'} onClick={restart} className="ui-btn ui-btn-lg">
              {busy === 'restart' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Power className="h-4 w-4" />} 重启
            </button>
            <button type="button" onClick={onRefresh} className="ui-btn ui-btn-lg">
              <RefreshCw className="h-4 w-4" /> 刷新
            </button>
          </>
        }
      />

      {sys?.pending_restart && (
        <Notice
          tone="warn"
          icon={AlertTriangle}
          action={
            <button type="button" onClick={restart} className="ui-btn">
              立即重启
            </button>
          }
        >
          有配置改动需要重启 proxyd 后生效（如配置导入、历史版本恢复）。
        </Notice>
      )}
      {hasUpdate && (
        <Notice
          tone="info"
          icon={ArrowUpCircle}
          action={
            vc?.url && (
              <a href={vc.url} target="_blank" rel="noreferrer" className="ui-btn">
                查看发布说明
              </a>
            )
          }
        >
          proxyd 有新版本 {vc?.latest}（当前 {vc?.current}）。
        </Notice>
      )}
      {ov.nodes.length === 0 && (
        <Notice
          tone="info"
          icon={Network}
          action={
            <button type="button" onClick={() => onNavigate('subs')} className="ui-btn ui-btn-primary">
              添加订阅
            </button>
          }
        >
          还没有可用节点：添加机场订阅、粘贴分享链接，或在「项目 · 机器」中一键自建节点。
        </Notice>
      )}

      <StatGrid>
        <Stat label="代理模式" icon={Waypoints} value={MODES.find((m) => m.id === ov.mode)?.label || ov.mode} sub="主端口的分流方式" />
        <Stat label="默认出口" icon={Globe2} value={proxy?.selected || '自动'} sub="PROXY 分组" onClick={() => onNavigate('groups')} />
        <Stat
          label="可用节点"
          icon={Network}
          value={`${alive} / ${ov.nodes.length}`}
          alert={ov.nodes.length > 0 && alive === 0}
          sub={`${ov.subscriptions.length} 个订阅 · ${ov.manual_nodes.length} 个手动节点`}
          onClick={() => onNavigate('nodes')}
        />
        <Stat label="TUN" icon={Shield} value={ov.tun.active ? '运行中' : ov.tun.enabled ? '未生效' : '关闭'} alert={ov.tun.enabled && !ov.tun.active} sub={ov.tun.active ? '接管本机全部流量' : '透明代理'} />
      </StatGrid>

      <TrafficCard />

      <div className="grid gap-4 lg:grid-cols-2">
        <KitCard flush title="代理控制" description="主端口的分流方式与系统接入">
          <div className="divide-y divide-hairline-soft">
            <Row title="代理模式" sub="规则 / 全局 / 直连">
              <Segmented value={ov.mode} options={MODES} busy={busy === 'mode'} onChange={(m) => post('mode', '/mode', { mode: m }, '代理模式已切换')} />
            </Row>
            <Row title="TUN 透明代理" sub={!ov.tun.allowed ? ov.tun.permission || '当前权限不允许开启 TUN' : '接管本机全部流量'}>
              <Toggle checked={ov.tun.enabled} busy={busy === 'tun'} disabled={!ov.tun.allowed && !ov.tun.enabled} onChange={(v) => post('tun', '/tun', { enabled: v }, v ? 'TUN 已开启' : 'TUN 已关闭')} />
            </Row>
            <Row title="系统代理" sub="将系统代理指向主端口">
              <Toggle checked={ov.system_proxy} busy={busy === 'sp'} onChange={(v) => post('sp', '/system-proxy', { enabled: v }, v ? '系统代理已开启' : '系统代理已关闭')} />
            </Row>
            <Row title="DNS 预设" sub={ov.dns_custom ? '配置文件中手写了 dns 段，预设暂不生效' : '解析策略'}>
              <Segmented value={ov.dns_preset || 'off'} options={DNS_PRESETS} busy={busy === 'dns'} onChange={(p) => post('dns', '/dns-preset', { preset: p }, 'DNS 预设已更新')} />
            </Row>
            {ov.adblock_enabled !== undefined && (
              <Row title="广告拦截" sub="规则模式下拦截广告与追踪域名">
                <Toggle checked={ov.adblock_enabled} busy={busy === 'adblock'} onChange={(v) => act('adblock', 'PUT', '/adblock', { enable: v }, v ? '广告拦截已开启' : '广告拦截已关闭')} />
              </Row>
            )}
          </div>
        </KitCard>

        <div className="space-y-4">
          <ServiceLinkCard services={services} />
          {ts && (
            <KitCard
              title="Tailscale 兼容"
              description="让 Tailscale / Headscale 控制面与 DERP 流量直连"
              actions={
                <Toggle
                  checked={ts.enabled}
                  busy={busy === 'tscompat'}
                  onChange={(v) => post('tscompat', '/tailscale-compat', { enabled: v, detect_enabled: ts.detect_enabled, control_hosts: ts.control_hosts || [] }, v ? 'Tailscale 兼容已开启' : 'Tailscale 兼容已关闭')}
                />
              }
            >
              <div className="space-y-2.5">
                <KV
                  k="控制服务器"
                  v={[...(ts.control_hosts || []), ...(ts.detected_control_hosts || []).filter((h) => !(ts.control_hosts || []).includes(h)).map((h) => h + '（探测）')]}
                />
                <KV k="MagicDNS 后缀" v={ts.detected_magicdns_suffixes || []} />
                <div className="pt-1 text-[12px] text-muted">在「设置」中可编辑控制服务器；「项目 · 机器」安装 Headscale 后会自动加入。</div>
              </div>
            </KitCard>
          )}
        </div>
      </div>
    </Page>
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
    <KitCard
      title="实时流量"
      description={cur?.downTotal !== undefined ? `累计 ↑${formatBytes(cur.upTotal || 0)} ↓${formatBytes(cur.downTotal || 0)}` : '经主端口与映射端口的全部代理流量'}
      actions={
        <div className="flex items-center gap-4 font-mono text-[12px] tabular-nums">
          <span className="flex items-center gap-1.5 text-body">
            <span className="h-2 w-2 rounded-full bg-tone-ok" /> <ArrowUp className="h-3 w-3 text-muted" /> {formatBytes(cur?.up || 0)}/s
          </span>
          <span className="flex items-center gap-1.5 text-body">
            <span className="h-2 w-2 rounded-full bg-primary" /> <ArrowDown className="h-3 w-3 text-muted" /> {formatBytes(cur?.down || 0)}/s
          </span>
        </div>
      }
    >
      {err ? (
        <div className="text-[13px] text-muted">流量数据暂不可用，正在重连…</div>
      ) : (
        <svg viewBox="0 0 100 30" preserveAspectRatio="none" className="h-20 w-full">
          <polyline points={pts('down')} fill="none" stroke="var(--color-primary)" strokeWidth="1.5" vectorEffect="non-scaling-stroke" />
          <polyline points={pts('up')} fill="none" stroke="var(--color-tone-ok)" strokeWidth="1.5" vectorEffect="non-scaling-stroke" />
        </svg>
      )}
    </KitCard>
  )
}
