/*
 * The notes module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services and UI come straight from the kernel packages, under the names the module's code
 * uses. Other modules' capabilities come through ./integrations (configured by the distribution).
 */
import { shellApi, type ShellApiInit } from '@workbench/shell'

export { ApiError } from '@workbench/sdk'
export {
  AIStatusCard,
  ShellLayout,
  ShellSlotActionBar as SlotActionBar,
  emitSettingsChanged,
  hostOpenModal,
  moduleSettingsTab,
  readHash,
  useFeatures,
  useLiveEvent,
  useRegisterShellCommands as useRegisterCommands,
  useRegisterShellSearch as useRegisterSearch,
  useSettingsChanged,
  useShellChrome as useShell,
  useSlotSlashItems,
  writeHash,
  type ShellCommand as CommandItem,
} from '@workbench/shell'
export {
  Dialog,
  Drawer,
  EmptyState,
  Field,
  FullscreenComposer,
  IS_MAC,
  MOD_LABEL,
  Notice,
  PaneSaveBar,
  Pill,
  RowMenu,
  Segmented,
  Tag,
  computeLineDiff,
  copyText,
  fmtAgo,
} from '@workbench/ui'

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'muted' | 'unknown' | 'neutral'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}

/** A deploy host as the publish dialog lists it. */
export interface Host {
  id: string
  name: string
  host?: string
  addr?: string
  port?: number
  user?: string
}
