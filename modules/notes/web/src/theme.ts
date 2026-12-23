import { createContext, useContext } from 'react'
import { CODE_THEMES, PROSE_THEMES, useCodeTheme } from '@workbench/ui/markdown'
import { DEFAULT_SETTINGS, type NotesSettings } from './api'

/** The reading themes notes offers (the prose themes of @workbench/ui/markdown). */
export const NOTE_THEMES = PROSE_THEMES

export { CODE_THEMES, useCodeTheme }

export const NoteSettingsContext = createContext<{
  settings: NotesSettings
  reload: () => void
  open: () => void
}>({
  settings: DEFAULT_SETTINGS,
  reload: () => {},
  open: () => {},
})

export const useNoteSettings = () => useContext(NoteSettingsContext)
