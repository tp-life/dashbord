/** 远程访问模块独占设备查询与工作区动作。只向宿主贡献可执行的命令和去重标识，不缓存设备列表。 */
import { FolderOpen, Monitor, Terminal } from 'lucide-react'
import type { ShellCommand } from '@workbench/shell'
import { openWorkspace, RA_BASE } from './api'
import { api } from './runtime'
import type { DeviceView } from './types'

const actions = [
  { purpose: 'files', label: '文件', icon: FolderOpen },
  { purpose: 'desktop', label: '远程桌面', icon: Monitor },
  { purpose: 'terminal', label: '快速终端', icon: Terminal },
] as const

/**
 * 接收 query（string，检索词）、signal（AbortSignal，随命令页输入取消）。
 * 返回当前设备可用的工作区命令和重复节点标识。无权限、离线或取消时返回空集合，不影响其他来源。
 */
export async function searchRemoteCommandsV1(query: string, signal: AbortSignal) {
  const commands: ShellCommand[] = []
  const covered: string[] = []
  const term = query.trim().toLowerCase()
  if (signal.aborted || !term || /^[@#]/.test(term)) return { commands, covered }
  let devices: DeviceView[]
  try {
    const response = await api<{ devices?: DeviceView[] }>(`${RA_BASE}/devices`, { signal })
    devices = response.devices || []
  } catch {
    return { commands, covered }
  }
  let count = 0
  for (const device of devices) {
    if (signal.aborted || count === 6) break
    if (!device.in_current_scope || !device.relay_authorized) continue
    const text = [device.display_name, device.host_name, device.alias, device.dns_name, device.primary_ip,
      ...(device.ips || []), ...(device.tags || [])].join(' ').toLowerCase()
    if (!text.includes(term)) continue
    const start = commands.length
    const deviceId = device.id
    for (const { purpose, label, icon } of actions) {
      if (!device.available_actions?.includes(purpose)) continue
      commands.push({
        id: `ra.${purpose}.${deviceId}`,
        category: '远程访问',
        title: `${label} · ${device.display_name}`,
        sub: `${device.primary_ip || device.host_name} · ${device.online ? '在线' : '离线'} · ${device.os || 'unknown'}`,
        icon,
        module: 'network',
        // 无参数，只交付设备标识和动作，不携带连接凭据。实际连接由工作区重新授权，失败在工作区显示。
        run: () => openWorkspace({ deviceId, purpose }),
      })
    }
    // 没有可用动作的节点仍应保留宿主的普通导航入口。
    if (commands.length === start) continue
    count += 1
    if (device.identity?.target_key) covered.push(device.identity.target_key)
    if (device.primary_ip) covered.push(device.primary_ip)
  }
  return { commands, covered }
}
