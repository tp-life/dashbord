import { notesMeta } from './meta'
import type { WorkbenchModuleUI } from '@workbench/sdk'

export { configureNotesIntegrations, getNotesIntegrations } from './integrations'
export type { NotesHostIntegrations, ArticleRefMode, PluginRefPick, HostAssetSource } from './integrations'
export { NotesModule } from './NotesModule'
export { NotesSettingsPane } from './SettingsPane'
export { QuickNote } from './QuickNote'
export { notesApi, noteTitle } from './api'
export type { Note, NotesSettings } from './api'

export const notesWorkbenchModule: WorkbenchModuleUI = {
  ...notesMeta,
  lazyPage: () => import('./NotesWorkbenchPage'),
}

export default notesWorkbenchModule
