import { shellApi, type ShellApiInit } from '@workbench/shell'

// The proxyd page's view of the shell (module contract v2, docs/plans/shell-convergence.md C4).
export { COPY_FAILED, Card, Dialog, EmptyState, Notice, Page, PageHeader, Pill, RowMenu, SearchField, Segmented, StatGrid, StatTile, Switch, Tag, Toolbar, copyText, formatBytes, formatTime } from '@workbench/ui'
export { ShellLayout, ShellSidebarNav as SidebarNav, startPolling, useHostInfo, useRegisterShellCommands as useRegisterCommands, useShellChrome as useShell, wsUrl, type ShellCommand as CommandItem, type SidebarNavItem as NavItem } from '@workbench/shell'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}
