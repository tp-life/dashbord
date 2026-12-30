/** FRP 独占隧道搜索和页面数据。外部只选择标签页、显示数字和挂载对应页面。 */
import { useCallback } from 'react'
import { Cable } from 'lucide-react'
import { useRegisterShellSearch, type ShellCommand, type ShellCommandSearch } from '@workbench/shell'
import { copyText, openLink, useShell } from './runtime'
import { FrpServersTab } from './FrpServers'
import { FrpClientsTab } from './FrpClients'
import { FrpTunnelsTab, publicAddr } from './FrpTunnels'
import { useFrp } from './FrpPages'
export { FrpMachinesV1 } from './networkMachines'

/**
 * 接收 active（boolean，组网前台状态），返回带计数和页面元素的第一版插槽。
 * 概览不可用时搜索返回空结果，各页保留自己的错误提示。仅实际挂载的页面启动轮询。
 */
export function useFrpNetworkV1(active: boolean) {
  const data = useFrp(active)
  const { ov } = data
  const { notify } = useShell()
  /** 接收 q（string，关键词）和 signal（AbortSignal），返回 Promise<ShellCommand[]>，取消时不交付旧命令。 */
  const search = useCallback<ShellCommandSearch>(async (q, signal) => {
    const term = q.trim().toLowerCase()
    if (!ov || !term || signal.aborted || !active) return []
    const items: ShellCommand[] = []
    const servers = new Map(ov.servers.map((s) => [s.id, s]))
    const clients = new Map(ov.clients.map((c) => [c.id, c]))
    for (const p of ov.proxies) {
      const client = clients.get(p.client_id)
      const addr = publicAddr(p, client ? servers.get(client.server_id) : undefined)
      if (!`${p.name} ${p.type} ${addr} ${p.local_port} ${p.remote_port} ${p.subdomain}`.toLowerCase().includes(term)) continue
      items.push({
        id: `frp-proxy-${p.id}`, category: 'FRP 隧道', title: `${p.name} (${p.type.toUpperCase()})`,
        sub: addr || `${p.local_ip}:${p.local_port}`, icon: Cable, module: 'network',
        /** 无参数、无返回值。剪贴板不可用时仍允许导航到隧道管理。 */
        run: () => {
          if (addr) void copyText(addr).then((ok) => notify(ok ? '已复制隧道地址' : '地址复制失败', !ok)).catch(() => notify('地址复制失败', true))
          openLink({ module: 'network', tab: 'frp-tunnels' })
        },
      })
      if (items.length === 8) break
    }
    return items
  }, [active, ov, notify])
  useRegisterShellSearch('network', search)
  return {
    version: 1 as const,
    'frp-servers': { count: ov?.servers.length, content: <FrpServersTab data={data} active={active} /> },
    'frp-clients': { count: ov?.clients.length, content: <FrpClientsTab data={data} active={active} /> },
    'frp-tunnels': { count: ov?.proxies.filter((p) => p.enabled).length, content: <FrpTunnelsTab data={data} active={active} /> },
  }
}
