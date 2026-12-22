import { shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The 项目 (projects) module's view of the shell (module contract v2,
 * docs/plans/shell-convergence.md C4): shell services come from @workbench/shell / @workbench/ui
 * under the names the module's code uses. 部署 / 本机服务 / 素材 / frp pieces live in ./integrations.
 */

export * from './hostTypes'
export {
  COPY_FAILED,
  Card,
  Dialog,
  EmptyState,
  Field,
  Notice,
  Page,
  PageHeader,
  Pill,
  RowMenu,
  SearchField,
  Segmented,
  SettingRow,
  Switch,
  Tag,
  Toolbar,
  copyText,
  formatBytes,
} from '@workbench/ui'
export {
  ModuleFooterSettings,
  ShellLayout,
  ShellSidebarNav as SidebarNav,
  ShellSlotActionBar as SlotActionBar,
  chooseDirectory,
  emitSettingsChanged,
  moduleSettingsTab,
  openLink,
  openRefEvent,
  openTaskEvent,
  readHash,
  startPolling,
  streamSSE,
  useCapability,
  useFeatures,
  useLiveEvent,
  useModuleLabel,
  useRegisterShellCommands as useRegisterCommands,
  useSettingsChanged,
  useShellChrome as useShell,
  writeHash,
  type ShellCommand as CommandItem,
  type SidebarNavItem as NavItem,
} from '@workbench/shell'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}

/** Capabilities the module checks (host feature probes). */
export const CAP = {
  projectScripts: 'projects.scripts',
  localServices: 'local.services',
  localBuild: 'local.build',
  fileBrowser: 'local.file_browser',
} as const

/** The 项目 tab of a 部署 page ("#deploy/projects" → "services"; 部署 and 本机服务 are merged into 项目). */
export function deployTabKey(tab: string): string {
  return tab === 'projects' ? 'services' : tab || 'overview'
}

/** The 项目 tab of a 本机服务 page ("#local/services" → "local-services"). */
export function localTabKey(tab: string): string {
  return tab === 'services' || tab === 'settings' ? 'local-' + tab : 'local'
}
