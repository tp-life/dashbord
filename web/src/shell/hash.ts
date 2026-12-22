import { canonicalModule as kernelCanonicalModule, type RoutingConfig } from '@workbench/shell'
import type { ModuleId } from './context'
import { rewriteLegacyHash } from './legacyRoutes'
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
export const canonicalModule: (id: ModuleId) => ModuleId = kernelCanonicalModule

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

/** The flagship's routing on top of the kernel's: merged modules and legacy pages (see shell/hostConfig.ts). */
export const flagshipRouting: RoutingConfig = {
  modules: () => [...BUILTIN_MODULES, ...CONNECTOR_IDS],
  mergedInto: MERGED_MODULES,
  legacyRedirects: rewriteLegacyHash,
  resolveAlias: (first, second) => {
    if (first === 'deploy') return { module: 'projects', tab: deployTabKey(second) }
    if (first === 'local') return { module: 'projects', tab: localTabKey(second) }
    // GitHub 动态 was a page of 开发 before it became its own module.
    if (first === 'devtools' && second === 'github') return { module: 'github', tab: 'inbox' }
    if (first === 'codelab') return { module: 'practice', tab: codelabTabKey(second) }
    if (first === 'tailscale' || first === 'frp') return { module: 'network', tab: second }
    // The legacy "#hosts" & co. (only names that are not modules themselves, e.g. not "#projects").
    if (LEGACY_DEPLOY_TABS.includes(first) && !BUILTIN_MODULES.includes(first) && !CONNECTOR_IDS.includes(first)) return { module: 'projects', tab: deployTabKey(first) }
    return null
  },
}

/** Fired on window when writeHash changes the address (the kernel's locationEvent() under the "dashbord" prefix). */
export const LOCATION_EVENT = 'dashbord:location'

export {
  initialTab,
  isKnownModule,
  isPluginModule,
  readHash,
  setKnownPluginPages,
  writeHash,
} from '@workbench/shell'
