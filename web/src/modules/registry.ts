import { lazy, type ComponentType, type LazyExoticComponent } from 'react'
import { Globe2, Network, Puzzle } from 'lucide-react'

/**
 * Frontend registry of connector modules. The backend manifest (GET /api/modules) decides which
 * are enabled; this maps an integration ID to its lazily loaded page and switcher appearance.
 * Adding a tool = backend Integration + one entry here.
 */
export interface ConnectorModuleDef {
  component: LazyExoticComponent<ComponentType<{ active: boolean }>>
  icon: any
  color: string
  sub: string
  /** Sidebar label overriding the connector title (e.g. 组网 for Tailscale + frp). */
  label?: string
}

export const CONNECTOR_MODULES: Record<string, ConnectorModuleDef> = {
  proxyd: {
    component: lazy(() => import('./proxyd/ProxydModule').then((m) => ({ default: m.ProxydModule }))),
    icon: Globe2,
    color: 'bg-sky-600 shadow-sky-600/30',
    sub: '本机代理 · proxyd',
  },
  tailscale: {
    component: lazy(() => import('./tailscale/TailscaleModule').then((m) => ({ default: m.TailscaleModule }))),
    icon: Network,
    color: 'bg-violet-600 shadow-violet-600/30',
    label: '组网',
    sub: 'Tailscale · frp 内网穿透',
  },
}

export const CONNECTOR_IDS = Object.keys(CONNECTOR_MODULES)

export const FALLBACK_CONNECTOR: Omit<ConnectorModuleDef, 'component'> = {
  icon: Puzzle,
  color: 'bg-slate-600 shadow-slate-600/30',
  sub: '外部工具',
}
