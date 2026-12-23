import { shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The hot module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services come from @workbench/shell / @workbench/ui under the names the module's code uses.
 * Cross-module actions (收藏, 生成卡片) are contributed to hot.item.actions by those modules (./setup).
 */

export {
  COPY_FAILED,
  Card,
  Drawer,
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
  Widget,
  copyText,
} from '@workbench/ui'
export {
  ShellLayout,
  ShellSidebarNav as SidebarNav,
  emitSettingsChanged,
  initialTab,
  moduleSettingsTab,
  readHash,
  streamSSE,
  useFeatures,
  useLiveEvent,
  useModuleSettingsTab,
  useRegisterShellCommands as useRegisterCommands,
  useShellChrome as useShell,
  writeHash,
  type ShellCommand as CommandItem,
  type SidebarNavItem as NavItem,
} from '@workbench/shell'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}
