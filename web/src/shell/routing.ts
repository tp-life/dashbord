import type { RoutingConfig } from '@workbench/shell'
import { CONNECTOR_IDS } from '../modules/registry'
import { ALL_BUILTIN_IDS } from './builtinModules'

/*
 * The flagship's routing on top of the kernel's (configured in shell/hostConfig.ts): merged
 * modules, their tab mapping, and old addresses the shell no longer serves.
 */

const BUILTIN_MODULES: readonly string[] = ALL_BUILTIN_IDS
const LEGACY_DEPLOY_TABS = ['overview', 'hosts', 'projects', 'deployments', 'init', 'cloudflare']

/**
 * 远程部署 and 本机服务 were merged into 项目, 源码 into 学习: their pages are tabs of that module. Old links ("#deploy/hosts",
 * events with module "deploy", the legacy "#hosts") keep working through this mapping.
 */
const MERGED_MODULES: Record<string, string> = {
  deploy: 'projects',
  local: 'projects',
  tailscale: 'network',
  frp: 'network',
  codelab: 'practice',
}

/** The projects-module tab of a deploy page ("projects" was the service library). */
function deployTabKey(tab: string): string {
  return tab === 'projects' ? 'services' : tab || 'overview'
}

/** The projects-module tab of a 本机服务 page ("#local/services" → "local-services"). */
function localTabKey(tab: string): string {
  return tab === 'services' || tab === 'settings' ? 'local-' + tab : 'local'
}

/** The practice-module tab of a 源码 page ("#codelab/recommended" → "recommended"). */
function codelabTabKey(tab: string): string {
  return tab === 'settings' ? 'codelab-settings' : tab || 'repos'
}

/*
 * The standalone phone shell ("#m/...") was removed in favour of the main shell's phone layout
 * (docs/plans/shell-convergence.md §6 C1). Its routes map to the main-shell page showing the same
 * content, so bookmarks and home-screen shortcuts keep working. The kernel rewrites them in place
 * (history.replaceState, no history entry) on startup and on every hashchange.
 */

/** The main-shell address for a legacy one, or null when `hash` needs no rewrite. */
function rewriteLegacyHash(hash: string): string | null {
  const raw = hash.replace(/^#\/?/, '')
  // 旧行情书签只重写到动态页面，不登记内置模块。未安装时由壳层按未知页面处理。
  if (raw === 'market' || raw.startsWith('market/')) return '#market-v2' + raw.slice('market'.length)
  if (raw !== 'm' && !raw.startsWith('m/')) return null
  const [, section = '', a = '', b = ''] = raw.split('/')
  if (section === 'notes') return a ? `#notes/${a}` : '#notes'
  if (section === 'agenda') return '#schedule'
  if (section === 'read') {
    if (a === 'a' && b) return `#rss/all/${b}`
    if (a === 'market') return '#market-v2'
    return '#rss'
  }
  // "#m" was the phone shell's quick-capture page.
  return '#home'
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

