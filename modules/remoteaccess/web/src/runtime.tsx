import { shellApi, type ShellApiInit } from '@workbench/shell'

export {
  authLostEvent,
  wsUrl,
  openLink,
  useLiveEvent,
  useShellChrome,
  useShellChrome as useShell,
  modKey,
  type ConfirmState,
} from '@workbench/shell'

export {
  Card,
  Dialog,
  EmptyState,
  Notice,
  Page,
  PageHeader,
  Pill,
  SearchField,
  Segmented,
  StatusDot,
  Tag,
  formatBytes,
  formatTime,
  useEscape,
} from '@workbench/ui'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}
