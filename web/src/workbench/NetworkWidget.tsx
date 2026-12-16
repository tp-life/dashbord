import { useCallback, useEffect, useState } from 'react'
import { ArrowUpRight, Cable, ExternalLink, Loader2, Network, Play, Plus, Shield, Square } from 'lucide-react'
import { api } from '../api'
import { useShell } from '../shell/context'
import { openLink, useLive, useLiveEvent } from '../shell/live'
import { Pill, StatusDot, Tag } from '../ui/kit'
import { CopyText } from '../modules/tailscale/frp/ConnectGuide'
import { type FrpProxy, type Overview, isP2P } from '../modules/tailscale/frp/FrpPages'
import { QuickExposeModal } from '../modules/tailscale/frp/QuickExposeModal'
import { localTarget, opensInBrowser, publicAddr } from '../modules/tailscale/frp/tunnelUtil'

interface TSStatusBrief {
  backend_state: string
  ips: string[]
  peers: { id: string; host_name: string; online: boolean; exit_node: boolean }[]
}

export function NetworkWidget({ active }: { active: boolean }) {
  const { connectors, notify } = useShell()
  const { summary } = useLive()
  const tsEnabled = Boolean(connectors.find((c) => c.id === 'tailscale')?.enabled)
  const [ts, setTs] = useState<TSStatusBrief | null>(null)
  const [frp, setFrp] = useState<Overview | null>(null)
  const [busyId, setBusyId] = useState('')
  const [exposing, setExposing] = useState(false)

  const load = useCallback(async () => {
    api<Overview>('/api/frp/overview')
      .then((r) => setFrp(r))
      .catch(() => {})
    if (tsEnabled) {
      api<TSStatusBrief>('/api/x/tailscale/status')
        .then((r) => setTs(r))
        .catch(() => setTs(null))
    } else {
      setTs(null)
    }
  }, [tsEnabled])

  useEffect(() => {
    if (active) load()
  }, [active, load])

  useLiveEvent(
    useCallback(
      (msg) => {
        if (!active) return
        if (msg.type === 'frp.changed' || msg.type === 'tailscale.changed' || msg.type === 'connector.detail') {
          load()
        }
      },
      [active, load],
    ),
  )

  const toggleProxy = async (p: FrpProxy) => {
    setBusyId(p.id)
    try {
      const r = await api<{ warning?: string }>(`/api/frp/proxies/${p.id}`, {
        method: 'PUT',
        body: JSON.stringify({ ...p, enabled: !p.enabled }),
      })
      notify(r.warning || (p.enabled ? `已停用隧道 ${p.name}` : `已启用隧道 ${p.name}`), Boolean(r.warning))
      await load()
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusyId('')
    }
  }

  const tsSummary = summary?.summaries.find((s) => s.module_id === 'tailscale')
  const onlinePeers = ts?.peers.filter((p) => p.online).length ?? 0
  const exitPeer = ts?.peers.find((p) => p.exit_node)
  const srvById = new Map((frp?.servers || []).map((s) => [s.id, s]))
  const cliById = new Map((frp?.clients || []).map((c) => [c.id, c]))
  const proxies = [...(frp?.proxies || [])].sort((a, b) => Number(b.enabled) - Number(a.enabled)).slice(0, 6)
  const enabledCount = frp?.proxies.filter((p) => p.enabled).length ?? 0

  return (
    <div className="ui-card flex h-full flex-col overflow-hidden">
      <div className="flex items-center justify-between border-b border-hairline-soft px-4 py-2.5">
        <div className="flex items-center gap-2 text-[13px] font-semibold text-ink">
          <Network className="h-4 w-4 text-violet-500" />
          <span>组网</span>
          {frp && (
            <span className="font-mono text-[11px] font-normal text-muted">
              {frp.servers.length} 服务端 · {enabledCount} 隧道
            </span>
          )}
        </div>
        <div className="flex items-center gap-1">
          {frp && frp.servers.length > 0 && !frp.local_unsupported && (
            <button
              type="button"
              onClick={() => setExposing(true)}
              className="rounded p-1 text-muted hover:bg-surface-strong hover:text-ink"
              title="暴露本地 Web"
              aria-label="暴露本地 Web"
            >
              <Plus className="h-3.5 w-3.5" />
            </button>
          )}
          <button
            type="button"
            onClick={() => openLink({ module: 'network', tab: 'headscale' })}
            className="rounded px-1.5 py-0.5 text-[11px] text-muted hover:bg-surface-strong hover:text-ink"
            title="打开 Headscale 控制面"
          >
            <Shield className="inline h-3 w-3" /> Headscale
          </button>
          <button
            type="button"
            onClick={() => openLink({ module: 'network', tab: tsEnabled ? 'overview' : 'frp-tunnels' })}
            className="rounded p-1 text-muted hover:bg-surface-strong hover:text-ink"
            title="打开组网模块"
          >
            <ArrowUpRight className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>

      {/* Tailscale summary strip */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-surface/40 px-4 py-2 text-[12px]">
        {tsEnabled ? (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <StatusDot tone={ts?.backend_state === 'Running' ? 'ok' : ts ? 'warn' : 'neutral'} />
              <span className="font-medium text-ink">Tailscale</span>
              <span className="text-muted">
                {ts ? (ts.backend_state === 'Running' ? `在线 ${onlinePeers}/${ts.peers.length}` : ts.backend_state) : tsSummary?.headline || '检测中…'}
              </span>
              {exitPeer && <Pill tone="info">出口 {exitPeer.host_name}</Pill>}
            </div>
            {ts?.ips?.[0] && (
              <div className="flex items-center gap-1 font-mono text-[11.5px] text-body">
                <span>{ts.ips[0]}</span>
                <CopyText text={ts.ips[0]} />
              </div>
            )}
          </>
        ) : (
          <div className="flex w-full items-center justify-between text-muted">
            <span>Tailscale 未启用（仅使用 FRP 内网穿透）</span>
            <button type="button" onClick={() => openLink({ module: 'network', tab: 'frp-tunnels' })} className="text-[11px] text-tone-info hover:underline">
              管理隧道
            </button>
          </div>
        )}
      </div>

      {/* FRP tunnels quick list */}
      <div className="min-h-0 flex-1 divide-y divide-hairline-soft overflow-y-auto px-4">
        {proxies.length === 0 ? (
          <div className="flex flex-col items-center justify-center gap-2 py-7 text-center text-[12px] text-muted">
            <Cable className="h-4 w-4 opacity-60" />
            <span>还没有 FRP 隧道</span>
            <button type="button" onClick={() => openLink({ module: 'network', tab: 'frp-tunnels' })} className="ui-btn h-7 px-2.5 text-[11.5px]">
              去创建隧道
            </button>
          </div>
        ) : (
          proxies.map((p) => {
            const c = cliById.get(p.client_id)
            const srv = c ? srvById.get(c.server_id) : undefined
            const addr = publicAddr(p, srv)
            const isBusy = busyId === p.id
            return (
              <div key={p.id} className={`flex items-center justify-between gap-2 py-2 text-[12px] ${p.enabled ? '' : 'opacity-55'}`}>
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <span className="truncate font-medium text-ink">{p.name}</span>
                    <Tag mono>{p.type.toUpperCase()}</Tag>
                  </div>
                  <div className="truncate font-mono text-[11px] text-muted">
                    {isP2P(p.type) || p.type === 'visitor' ? localTarget(p) : addr || localTarget(p)}
                  </div>
                </div>
                <div className="flex shrink-0 items-center gap-0.5">
                  {addr && (
                    <>
                      <CopyText text={addr} />
                      {opensInBrowser(p) && (
                        <a href={addr} target="_blank" rel="noreferrer" className="rounded p-1 text-muted hover:bg-surface-strong hover:text-ink" title="浏览器打开">
                          <ExternalLink className="h-3.5 w-3.5" />
                        </a>
                      )}
                    </>
                  )}
                  <button
                    type="button"
                    disabled={isBusy}
                    onClick={() => toggleProxy(p)}
                    className="rounded p-1 text-muted hover:bg-surface-strong hover:text-ink"
                    title={p.enabled ? '停用隧道' : '启用隧道'}
                  >
                    {isBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : p.enabled ? <Square className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
                  </button>
                </div>
              </div>
            )
          })
        )}
      </div>
      {exposing && <QuickExposeModal open onClose={() => setExposing(false)} onExposed={() => void load()} />}
    </div>
  )
}
