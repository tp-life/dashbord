import { shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The Star 管理 (github) module's view of the shell (module contract v2,
 * docs/plans/shell-convergence.md C4): shell services come from @workbench/shell / @workbench/ui
 * under the names the module's code uses. Clone / import / README rendering live in ./integrations.
 */

export {
  Card,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Notice,
  Page,
  PageHeader,
  PaneSaveBar,
  Pill,
  SearchField,
  Segmented,
  SettingRow,
  StatusDot,
  Switch,
  Tag,
  Toolbar,
  Widget,
} from '@workbench/ui'
export {
  ShellLayout,
  ShellSidebarNav as SidebarNav,
  emitSettingsChanged,
  initialTab,
  moduleSettingsTab,
  readHash,
  useFeatures,
  useLiveEvent,
  useModuleSettingsTab,
  useModuleSummary,
  useRegisterShellCommands as useRegisterCommands,
  useSettingsChanged,
  useShellChrome as useShell,
  writeHash,
  type ShellCommand as CommandItem,
  type SidebarNavItem as NavItem,
} from '@workbench/shell'

export type ApiRequestInit = ShellApiInit

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}
