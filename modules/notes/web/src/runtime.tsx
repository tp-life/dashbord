/*
 * The notes module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services and UI come straight from the kernel packages, under the names the module's code
 * uses. Other modules' capabilities come through ./integrations (configured by the distribution).
 */
import type { ActionSlotContribution, WorkbenchModuleContext } from '@workbench/sdk'
import { shellApi, type ShellApiInit } from '@workbench/shell'
import type { NotesSelectionPayload } from './contract'

export { ApiError } from '@workbench/sdk'
export {
  AIStatusCard,
  ShellLayout,
  ShellSlotActionBar as SlotActionBar,
  emitSettingsChanged,
  hostOpenModal,
  moduleSettingsTab,
  openLink,
  readHash,
  type UiLink,
  useFeatures,
  useLiveEvent,
  useRegisterShellCommands as useRegisterCommands,
  useRegisterShellSearch as useRegisterSearch,
  useSettingsChanged,
  useShellChrome as useShell,
  useSlotActions,
  useSlotBlocks,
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

// ---------------------------------------------------------------- module context (bound by setupNotes)

let notesCtx: WorkbenchModuleContext | null = null

export function bindNotesContext(ctx: WorkbenchModuleContext | null) {
  notesCtx = ctx
}

/** notes' module context (null outside a v2 shell): capabilities and slots for code outside React hooks. */
export function getNotesContext(): WorkbenchModuleContext | null {
  return notesCtx
}

/** The enabled notes.editor.selection actions for a selection right now (e.g. when a context menu opens). */
export function selectionActionsFor(payload: NotesSelectionPayload): ActionSlotContribution<NotesSelectionPayload>[] {
  return (notesCtx?.slots.getActions('notes.editor.selection', payload) || []) as ActionSlotContribution<NotesSelectionPayload>[]
}
