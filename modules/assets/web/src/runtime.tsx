import { shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The assets module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * every service comes from @workbench/shell / @workbench/ui under the names the module's code uses.
 */

export {
  COPY_FAILED,
  Card,
  Dialog,
  EmptyState,
  Field,
  Notice,
  Segmented,
  SettingRow,
  Switch,
  Widget,
  copyText,
  formatBytes,
  useEscape,
} from '@workbench/ui'
export {
  ConfirmModal,
  PathPickButton,
  ShellLayout,
  locationEvent,
  openLink,
  readHash,
  useAudioPlayer,
  useFeatures,
  useLiveEvent,
  useShellChrome as useShell,
  writeHash,
  type ConfirmState,
} from '@workbench/shell'

export type ApiRequestInit = ShellApiInit

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}
