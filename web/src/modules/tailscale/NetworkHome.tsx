/** Tailscale 首页只读取连接状态，连接器关闭或离开首页后丢弃本次快照。 */
import { useCallback, useEffect, useState } from 'react'
import { CopyText } from './CopyText'
import { openLink, useLive } from '@workbench/shell'
import { api, Pill, StatusDot, useLiveEvent, useShell } from './runtime'

interface TSStatusBrief {
  backend_state: string
  ips: string[]
  peers: { id: string; host_name: string; online: boolean; exit_node: boolean }[]
}

/** 无参数，返回连接状态和当前设备地址，读取失败时不再展示上次的出口与地址。 */
export function TailscaleNetworkHomeV1() {
  const { connectors } = useShell()
  const { summary } = useLive()
  const tsEnabled = Boolean(connectors.find((c) => c.id === 'tailscale')?.enabled)
  const [ts, setTs] = useState<TSStatusBrief | null>(null)
  const [failed, setFailed] = useState(false)
  const [revision, refresh] = useState(0)

  useLiveEvent(useCallback((msg) => {
    if (tsEnabled && ['tailscale.changed', 'connector.detail', 'reset'].includes(msg.type)) refresh((n) => n + 1)
  }, [tsEnabled]))
  useEffect(() => {
    if (!tsEnabled) {
      setTs(null)
      setFailed(false)
      return
    }
    // 连接器切换会改变目标机器，不能让前一次请求覆盖新目标的地址。
    const controller = new AbortController()
    const { signal } = controller
    api<TSStatusBrief>('/api/x/tailscale/status', { signal }).then((next) => {
      if (signal.aborted) return
      setTs(next)
      setFailed(false)
    }).catch(() => {
      if (signal.aborted) return
      setTs(null)
      setFailed(true)
    })
    return () => controller.abort()
  }, [tsEnabled, revision])

  const tsSummary = summary?.summaries.find((s) => s.module_id === 'tailscale')
  const onlinePeers = ts?.peers.filter((p) => p.online).length ?? 0
  const exitPeer = ts?.peers.find((p) => p.exit_node)
  return (
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-surface/40 px-4 py-2 text-[12px]">
        {tsEnabled ? (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <StatusDot tone={ts?.backend_state === 'Running' ? 'ok' : ts ? 'warn' : 'neutral'} />
              <span className="font-medium text-ink">Tailscale</span>
              <span className="text-muted">
                {ts ? (ts.backend_state === 'Running' ? `在线 ${onlinePeers}/${ts.peers.length}` : ts.backend_state) : failed ? '状态暂不可用' : tsSummary?.headline || '检测中…'}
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
            <span>Tailscale 未启用</span>
            <button type="button" onClick={() => openLink({ module: 'network', tab: 'frp-tunnels' })} className="text-[11px] text-tone-info hover:underline">
              管理隧道
            </button>
          </div>
        )}
      </div>

  )
}
