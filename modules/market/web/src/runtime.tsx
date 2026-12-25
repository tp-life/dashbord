import { listSceneWarnings, shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The market module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services come from @workbench/shell / @workbench/ui under the names the module's code uses.
 */

export { Card, Notice, Page, PageHeader, RowMenu, Segmented, Switch, useEscape, useFocusTrap, type MenuEntry } from '@workbench/ui'
export {
  ModuleFooterSettings,
  ShellLayout,
  ShellSidebarNav as SidebarNav,
  initialTab,
  isPageHidden,
  moduleSettingsTab,
  openRefEvent as getOpenRefEvent,
  pageNotificationsEnabled,
  readHash,
  startPolling,
  streamSSE,
  subscribePageVisibility,
  useLiveEvent,
  usePageVisible,
  useRegisterShellCommands as useRegisterCommands,
  useShellChrome as useShell,
  writeHash,
  type ShellCommand as CommandItem,
  type SidebarNavItem as NavItem,
} from '@workbench/shell'

export type MarketSort = 'custom' | 'up' | 'down' | 'amount'

export type ApiRequestInit = ShellApiInit

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}

/** Active warnings of a scene (the distribution's warnings source; the open-day reminder). */
export function listActiveWarnings(scene: string) {
  return listSceneWarnings(scene)
}

export function sortQuotes<T extends { price: number; change_pct: number; amount: number }>(items: T[], sort: MarketSort): T[] {
  if (sort === 'custom') return items
  const out = [...items]
  const has = (q: T) => (q.price ? 0 : 1)
  if (sort === 'up') out.sort((a, b) => has(a) - has(b) || b.change_pct - a.change_pct)
  if (sort === 'down') out.sort((a, b) => has(a) - has(b) || a.change_pct - b.change_pct)
  if (sort === 'amount') out.sort((a, b) => b.amount - a.amount)
  return out
}
