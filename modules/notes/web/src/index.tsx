import { notesMeta } from './meta'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { setupNotes } from './setup'

export type { PluginRefPick } from './pluginRef'
export type * from './contract'
export { NotesModule } from './NotesModule'
export { NotesSettingsPane } from './SettingsPane'
export { QuickNote } from './QuickNote'
export { notesApi, noteTitle } from './api'
export type { Note, NotesSettings } from './api'

export const notesWorkbenchModule: WorkbenchModuleUI = {
  ...notesMeta,
  lazyPage: () => import('./NotesWorkbenchPage'),
  setup: setupNotes,
}

export default notesWorkbenchModule
