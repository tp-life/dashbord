import { shellApi, type ShellApiInit } from '@workbench/shell'
export { openDeployHost } from '@workbench-modules/deploy/runtime'

// The tailscale page's view of the shell (module contract v2, docs/plans/shell-convergence.md C4).
export { Card, EmptyState, Notice, Page, PageHeader, Pill, Segmented, StatGrid, StatTile, StatusDot, Tag, formatBytes, formatTime } from '@workbench/ui'
export { ShellLayout, ShellSidebarNav as SidebarNav, startPolling, useLiveEvent, useRegisterShellCommands as useRegisterCommands, useRegisterShellSearch as useRegisterSearch, useShellChrome as useShell, type ShellCommand as CommandItem, type ShellCommandSearch as CommandSearch, type SidebarNavItem as NavItem } from '@workbench/shell'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}
