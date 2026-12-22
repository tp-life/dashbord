import { shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The warnings (告警) module's view of the shell (module contract v2,
 * docs/plans/shell-convergence.md C4): shell services come from @workbench/shell / @workbench/ui.
 */

export { Dialog, EmptyState, Field, Notice, Pill, Segmented, Tag, Widget, type UIKitTone as Tone } from '@workbench/ui'
export { useFeatures, useLiveEvent, useShellChrome as useShell } from '@workbench/shell'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}
