import { shellApi, type ShellApiInit } from '@workbench/shell'

// 组网页只依赖宿主通用服务，机器选择与导航通过当前页面的可选插槽提供。
export { Card, EmptyState, Notice, Page, PageHeader, Pill, Segmented, StatGrid, StatTile, StatusDot, Tag, formatBytes, formatTime } from '@workbench/ui'
export { ShellLayout, ShellSidebarNav as SidebarNav, startPolling, useLiveEvent, useRegisterShellCommands as useRegisterCommands, useRegisterShellSearch as useRegisterSearch, useShellChrome as useShell, type ShellCommand as CommandItem, type ShellCommandSearch as CommandSearch, type SidebarNavItem as NavItem } from '@workbench/shell'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}
