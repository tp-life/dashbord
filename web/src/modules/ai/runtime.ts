import { shellApi, type ShellApiInit } from '@workbench/shell'

// The ai page's view of the shell (module contract v2, docs/plans/shell-convergence.md C4).
export { emitSettingsChanged, useLive, useShellChrome as useShell } from '@workbench/shell'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}
