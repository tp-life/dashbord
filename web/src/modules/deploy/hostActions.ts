import type {
  ComponentStatus,
  Host,
  HostActionsSettings,
  HostExtensionKey,
} from '../../types'
import { inTailnet } from './platform'

export interface HostExtensionMeta {
  key: HostExtensionKey
  label: string
  shortLabel: string
  description: string
  connector: 'tailscale' | 'proxyd'
  connectorLabel: string
  linuxOnly?: boolean
}

export const HOST_EXTENSION_LIST: HostExtensionMeta[] = [
  {
    key: 'tailscale',
    label: 'Tailscale',
    shortLabel: 'Tailscale',
    description: '加入私有 tailnet 组网，支持免公网直连与自动切换内网地址',
    connector: 'tailscale',
    connectorLabel: '组网 (Tailscale)',
  },
  {
    key: 'headscale',
    label: 'Headscale',
    shortLabel: 'Headscale',
    description: '自托管 Tailscale 控制服务器（私有控制面 + DERP）',
    connector: 'tailscale',
    connectorLabel: '组网 (Tailscale)',
    linuxOnly: true,
  },
  {
    key: 'frps',
    label: 'frps 服务端',
    shortLabel: 'frps',
    description: '内网穿透服务端，接收内网 frpc 隧道与 HTTPS 泛域名转发',
    connector: 'tailscale',
    connectorLabel: '组网 (Tailscale)',
    linuxOnly: true,
  },
  {
    key: 'frpc',
    label: 'frpc 客户端',
    shortLabel: 'frpc',
    description: '内网穿透客户端，将本机端口/服务映射到公网 frps',
    connector: 'tailscale',
    connectorLabel: '组网 (Tailscale)',
  },
  {
    key: 'proxynode',
    label: '自建代理节点',
    shortLabel: '代理节点',
    description: '一键部署 Xray VLESS + Reality 代理节点并可同步至 proxyd',
    connector: 'proxyd',
    connectorLabel: '代理 (proxyd)',
    linuxOnly: true,
  },
]

export const HOST_EXTENSION_MAP: Record<HostExtensionKey, HostExtensionMeta> = HOST_EXTENSION_LIST.reduce(
  (acc, item) => {
    acc[item.key] = item
    return acc
  },
  {} as Record<HostExtensionKey, HostExtensionMeta>,
)

export interface BuiltinQuickActionDef {
  id: string
  label: string
  description: string
}

export const HOST_BUILTIN_ACTIONS: BuiltinQuickActionDef[] = [
  { id: 'workbench.ops', label: '运维速览', description: '在行菜单中直达监听端口、进程、Docker 与系统服务' },
  { id: 'workbench.sftp', label: '文件（SFTP）', description: '在行菜单中直达远程文件管理与在线配置编辑' },
  { id: 'ssh.copy', label: '复制 SSH 命令', description: '一键复制包含端口、密钥路径与 -J 跳板机链的 ssh 命令' },
  { id: 'workbench.shortcuts', label: '快捷与维护', description: '直达自定义快捷命令、SSH 免密推送与系统日志' },
  { id: 'init', label: '新机初始化', description: '打开该机器的批量初始化脚本弹窗' },
]

export const DEFAULT_HOST_ACTIONS_SETTINGS: HostActionsSettings = {
  prefs: {
    extensions: {
      tailscale: 'auto',
      headscale: 'auto',
      frps: 'auto',
      frpc: 'auto',
      proxynode: 'auto',
    },
    extension_order: ['tailscale', 'headscale', 'frps', 'frpc', 'proxynode'],
    pinned_builtin: ['workbench.ops', 'workbench.sftp', 'ssh.copy'],
  },
  connector_states: { tailscale: false, proxyd: false },
  effective_extensions: {
    tailscale: false,
    headscale: false,
    frps: false,
    frpc: false,
    proxynode: false,
  },
}

export interface InstalledComponentBadge {
  key: HostExtensionKey
  label: string
  running: boolean
  managed?: boolean
  version?: string
  summary?: string
}

/** Extracts installed components from a Host (with backward-compatible Tailscale fallback). */
export function getHostInstalledComponents(h: Host): InstalledComponentBadge[] {
  const c = h.components
  const badges: InstalledComponentBadge[] = []
  const push = (key: HostExtensionKey, st?: ComponentStatus) => {
    if (!st?.installed) return
    badges.push({
      key,
      label: HOST_EXTENSION_MAP[key].shortLabel,
      running: Boolean(st.running),
      managed: st.managed,
      version: st.version,
      summary: st.summary,
    })
  }
  if (c) {
    push('tailscale', c.tailscale)
    push('headscale', c.headscale)
    push('frps', c.frps)
    push('frpc', c.frpc)
    push('proxynode', c.proxynode)
  }
  // Fallback when host hasn't been re-probed with components_json yet
  if (!badges.some((b) => b.key === 'tailscale') && (h.installed_tools?.tailscale || inTailnet(h))) {
    badges.unshift({
      key: 'tailscale',
      label: 'Tailscale',
      running: inTailnet(h),
      summary: h.tailscale_ips?.[0] || '',
    })
  }
  return badges
}

/** Builds a copy-ready `ssh` CLI command including `-p`, `-i` (when key_file) and full `-J` bastion chain. */
export function buildSSHCommand(host: Host, allHosts: Host[]): string {
  const byId = new Map(allHosts.map((h) => [h.id, h]))
  const hops: Host[] = []
  const visited = new Set<string>([host.id])
  let curId = host.jump_host_id
  for (let depth = 0; curId && depth < 5; depth++) {
    if (visited.has(curId)) break
    visited.add(curId)
    const hop = byId.get(curId)
    if (!hop) break
    hops.unshift(hop)
    curId = hop.jump_host_id
  }

  const parts: string[] = ['ssh']
  if (hops.length > 0) {
    const jumpSpec = hops
      .map((hop) => `${hop.username}@${hop.host}${hop.port && hop.port !== 22 ? `:${hop.port}` : ''}`)
      .join(',')
    parts.push('-J', jumpSpec)
  }
  if (host.auth_type === 'key_file') {
    const keyPath = (host.local_key_path || host.key_path || '').trim()
    if (keyPath) {
      parts.push('-i', /\s/.test(keyPath) ? `"${keyPath}"` : keyPath)
    }
  }
  if (host.port && host.port !== 22) {
    parts.push('-p', String(host.port))
  }
  parts.push(`${host.username}@${host.host}`)
  return parts.join(' ')
}

export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    try {
      const ta = document.createElement('textarea')
      ta.value = text
      ta.style.position = 'fixed'
      ta.style.opacity = '0'
      document.body.appendChild(ta)
      ta.select()
      const ok = document.execCommand('copy')
      document.body.removeChild(ta)
      return ok
    } catch {
      return false
    }
  }
}
