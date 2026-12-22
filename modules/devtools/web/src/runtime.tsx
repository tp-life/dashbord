import { shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The 开发工具 (devtools) module's view of the shell (module contract v2,
 * docs/plans/shell-convergence.md C4): shell services come from @workbench/shell / @workbench/ui
 * under the names the module's code uses.
 */

export { COPY_FAILED, Dialog, Field, Notice, Pill, RowMenu, Segmented, SettingRow, Switch, Tag, copyText, formatBytes } from '@workbench/ui'
export {
  ShellLayout,
  authLostEvent as getAuthLostEvent,
  useLiveEvent,
  useRegisterShellCommands as useRegisterCommands,
  useShellChrome as useShell,
  writeHash,
  wsUrl,
  type ShellCommand as CommandItem,
} from '@workbench/shell'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}
