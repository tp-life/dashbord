import type { ModuleId } from './context'
import { CONNECTOR_IDS } from '../modules/registry'
import { ALL_BUILTIN_IDS } from './builtinModules'

const BUILTIN_MODULES: readonly ModuleId[] = ALL_BUILTIN_IDS
const LEGACY_DEPLOY_TABS = ['overview', 'hosts', 'projects', 'deployments', 'init', 'cloudflare']

/**
 * 远程部署 and 本机服务 were merged into 项目, 源码 into 学习: their pages are tabs of that module. Old links ("#deploy/hosts",
 * events with module "deploy", the legacy "#hosts") keep working through this mapping.
 */
export const MERGED_MODULES: Record<string, ModuleId> = {
  deploy: 'projects',
  local: 'projects',
  tailscale: 'network',
  frp: 'network',
  codelab: 'practice',
}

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

/** The practice-module tab of a 源码 page ("#codelab/recommended" → "recommended"). */
export function codelabTabKey(tab: string): string {
  return tab === 'settings' ? 'codelab-settings' : tab || 'repos'
}

/*
 * Frontend plugin pages are modules too ("#pomodoro-player/focus"). Their IDs are only known once
 * GET /api/plugins answers, so until then any plugin-shaped ID is accepted: the first load of a
 * plugin page link must not bounce to the workbench before the list arrives (App falls back to home
 * only after the list is loaded and the plugin is not there).
 */
let pluginIds: Set<string> | null = null
const PLUGIN_ID_RE = /^[a-z0-9][a-z0-9-]{1,47}$/

export function setKnownPluginPages(ids: string[]) {
  pluginIds = new Set(ids)
}

export function isPluginModule(id: string): boolean {
  if (BUILTIN_MODULES.includes(id) || CONNECTOR_IDS.includes(id) || id in MERGED_MODULES || LEGACY_DEPLOY_TABS.includes(id)) return false
  return pluginIds ? pluginIds.has(id) : PLUGIN_ID_RE.test(id)
}

export function isKnownModule(id: string): boolean {
  return BUILTIN_MODULES.includes(id) || CONNECTOR_IDS.includes(id) || isPluginModule(id)
}

/** Parses "#local/services" -> {module:'local', tab:'services'}; legacy "#hosts" maps to the deploy module. */
export function readHash(): { module: ModuleId | null; tab: string } {
  const raw = window.location.hash.replace(/^#\/?/, '')
  const [first, second = ''] = raw.split('/')
  if (first === 'deploy') return { module: 'projects', tab: deployTabKey(second) }
  if (first === 'local') return { module: 'projects', tab: localTabKey(second) }
  // GitHub 动态 was a page of 开发 before it became its own module.
  if (first === 'devtools' && second === 'github') return { module: 'github', tab: 'inbox' }
  if (first === 'codelab') return { module: 'practice', tab: codelabTabKey(second) }
  if (first === 'tailscale' || first === 'frp') return { module: 'network', tab: second }
  if (BUILTIN_MODULES.includes(first) || CONNECTOR_IDS.includes(first)) return { module: first, tab: second }
  if (LEGACY_DEPLOY_TABS.includes(first)) return { module: 'projects', tab: deployTabKey(first) }
  if (isPluginModule(first)) return { module: first, tab: safeDecode(second) }
  return { module: null, tab: '' }
}

/** Fired on window when writeHash changes the address (replaceState fires no hashchange). */
export const LOCATION_EVENT = 'dashbord:location'

export function writeHash(module: ModuleId, tab: string) {
  const next = `#${module}/${tab}`
  if (window.location.hash === next) return
  window.history.replaceState(null, '', next)
  window.dispatchEvent(new Event(LOCATION_EVENT))
}

/** Tab state for a module, persisted in the URL hash. */
export function initialTab<T extends string>(module: ModuleId, valid: readonly T[], fallback: T): T {
  const h = readHash()
  if (h.module === module && valid.includes(h.tab as T)) return h.tab as T
  return fallback
}

function safeDecode(s: string): string {
  try {
    return decodeURIComponent(s)
  } catch {
    return s
  }
}
