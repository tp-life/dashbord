/** Offline vector architecture icons (24x24 viewBox paths) embedded directly into SVG nodes. */
export interface ArchIconDef {
  id: string
  label: string
  category: 'client' | 'compute' | 'data' | 'infra'
  defaultPalette: 'blue' | 'green' | 'teal' | 'amber' | 'rose' | 'purple' | 'slate'
  /** SVG path `d` strings inside a 24x24 coordinate space. */
  paths: string[]
}

export const ARCH_ICONS: ArchIconDef[] = [
  {
    id: 'user',
    label: '用户 / 客户端',
    category: 'client',
    defaultPalette: 'blue',
    paths: ['M19 21v-2a4 4 0 0 0-4-4H9a4 4 0 0 0-4 4v2', 'M12 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8z'],
  },
  {
    id: 'browser',
    label: 'Web 浏览器',
    category: 'client',
    defaultPalette: 'blue',
    paths: ['M3 5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5z', 'M3 9h18', 'M7 6h.01', 'M10 6h.01'],
  },
  {
    id: 'mobile',
    label: '移动端 App',
    category: 'client',
    defaultPalette: 'teal',
    paths: ['M7 2h10a2 2 0 0 1 2 2v16a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2z', 'M12 18h.01'],
  },
  {
    id: 'gateway',
    label: 'API 网关',
    category: 'infra',
    defaultPalette: 'purple',
    paths: ['M4 12h16', 'M12 4v16', 'M4 8l4 4-4 4', 'M20 8l-4 4 4 4', 'M8 4l4 4 4-4'],
  },
  {
    id: 'lb',
    label: '负载均衡',
    category: 'infra',
    defaultPalette: 'purple',
    paths: ['M4 12h6', 'M14 6h6', 'M14 12h6', 'M14 18h6', 'M10 12l4-6', 'M10 12l4 6', 'M10 12h4'],
  },
  {
    id: 'service',
    label: '微服务 / 后端',
    category: 'compute',
    defaultPalette: 'blue',
    paths: ['M4 6a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v4a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6z', 'M4 16a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v2a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2v-2z', 'M8 8h.01', 'M8 17h.01'],
  },
  {
    id: 'worker',
    label: '异步任务 / Worker',
    category: 'compute',
    defaultPalette: 'teal',
    paths: ['M12 3v3', 'M12 18v3', 'M3 12h3', 'M18 12h3', 'M5.6 5.6l2.1 2.1', 'M16.3 16.3l2.1 2.1', 'M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z'],
  },
  {
    id: 'ai',
    label: 'AI / LLM 服务',
    category: 'compute',
    defaultPalette: 'purple',
    paths: ['M12 3l1.9 5.1L19 10l-5.1 1.9L12 17l-1.9-5.1L5 10l5.1-1.9L12 3z', 'M19 15l.8 2.2L22 18l-2.2.8L19 21l-.8-2.2L16 18l2.2-.8L19 15z'],
  },
  {
    id: 'db',
    label: '关系数据库',
    category: 'data',
    defaultPalette: 'green',
    paths: ['M4 6c0 1.66 3.58 3 8 3s8-1.34 8-3-3.58-3-8-3-8 1.34-8 3z', 'M4 6v12c0 1.66 3.58 3 8 3s8-1.34 8-3V6', 'M4 12c0 1.66 3.58 3 8 3s8-1.34 8-3'],
  },
  {
    id: 'cache',
    label: 'Redis / 缓存',
    category: 'data',
    defaultPalette: 'rose',
    paths: ['M13 2L3 14h7l-1 8 10-12h-7l1-8z'],
  },
  {
    id: 'mq',
    label: '消息队列 MQ',
    category: 'data',
    defaultPalette: 'amber',
    paths: ['M4 6h16v12H4z', 'M8 6v12', 'M12 6v12', 'M16 6v12'],
  },
  {
    id: 'oss',
    label: '对象存储 OSS',
    category: 'data',
    defaultPalette: 'amber',
    paths: ['M4 7l8-4 8 4-8 4-8-4z', 'M4 12l8 4 8-4', 'M4 17l8 4 8-4'],
  },
  {
    id: 'cdn',
    label: 'CDN / 边缘节点',
    category: 'infra',
    defaultPalette: 'teal',
    paths: ['M12 2a10 10 0 1 0 0 20 10 10 0 0 0 0-20z', 'M2 12h20', 'M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z'],
  },
  {
    id: 'cloud',
    label: '云服务 / 外部系统',
    category: 'infra',
    defaultPalette: 'slate',
    paths: ['M17.5 19H9a7 7 0 1 1 6.71-9h1.79a4.5 4.5 0 1 1 0 9z'],
  },
  {
    id: 'firewall',
    label: '鉴权 / 防火墙',
    category: 'infra',
    defaultPalette: 'rose',
    paths: ['M12 3l7 3v5c0 5-3.5 8.5-7 10-3.5-1.5-7-5-7-10V6l7-3z', 'M9.5 12l1.8 1.8 3.5-3.6'],
  },
  {
    id: 'monitor',
    label: '监控 / 可观测',
    category: 'infra',
    defaultPalette: 'green',
    paths: ['M3 12h4l3-7 4 14 3-7h4'],
  },
]

export const ARCH_ICON_MAP: Record<string, ArchIconDef> = Object.fromEntries(ARCH_ICONS.map((i) => [i.id, i]))

export function getArchIcon(id?: string): ArchIconDef {
  if (id && ARCH_ICON_MAP[id]) return ARCH_ICON_MAP[id]
  return ARCH_ICON_MAP.service
}
