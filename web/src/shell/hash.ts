import type { ModuleId } from './context'
import { CONNECTOR_IDS } from '../modules/registry'

const BUILTIN_MODULES: ModuleId[] = ['home', 'projects', 'local', 'schedule', 'notes', 'rss', 'market']
const LEGACY_DEPLOY_TABS = ['overview', 'hosts', 'projects', 'deployments', 'init', 'cloudflare']

/**
 * 远程部署 and 本机服务 were merged into 项目: its pages are tabs of the projects module. Old links ("#deploy/hosts",
 * events with module "deploy", the legacy "#hosts") keep working through this mapping.
 */
export const MERGED_MODULES: Record<string, ModuleId> = { deploy: 'projects', local: 'projects' }

/** Normalizes a module id that was merged into another one. */
export function canonicalModule(id: ModuleId): ModuleId {
  return MERGED_MODULES[id] || id
}

/** The projects-module tab of a deploy page ("projects" was the service library). */
export function deployTabKey(tab: string): string {
  return tab === 'projects' ? 'services' : tab || 'overview'
}

/** The projects-module tab of a 本机服务 page ("#local/services" → "local-services"). */
export function localTabKey(tab: string): string {
  return tab === 'services' || tab === 'settings' ? 'local-' + tab : 'local'
}

export function isKnownModule(id: string): boolean {
  return BUILTIN_MODULES.includes(id) || CONNECTOR_IDS.includes(id)
}

/** Parses "#local/services" -> {module:'local', tab:'services'}; legacy "#hosts" maps to the deploy module. */
export function readHash(): { module: ModuleId | null; tab: string } {
  const raw = window.location.hash.replace(/^#\/?/, '')
  const [first, second = ''] = raw.split('/')
  if (first === 'deploy') return { module: 'projects', tab: deployTabKey(second) }
  if (first === 'local') return { module: 'projects', tab: localTabKey(second) }
  if (isKnownModule(first)) return { module: first, tab: second }
  if (LEGACY_DEPLOY_TABS.includes(first)) return { module: 'projects', tab: deployTabKey(first) }
  return { module: null, tab: '' }
}

export function writeHash(module: ModuleId, tab: string) {
  const next = `#${module}/${tab}`
  if (window.location.hash !== next) window.history.replaceState(null, '', next)
}

/** Tab state for a module, persisted in the URL hash. */
export function initialTab<T extends string>(module: ModuleId, valid: readonly T[], fallback: T): T {
  const h = readHash()
  if (h.module === module && valid.includes(h.tab as T)) return h.tab as T
  return fallback
}
