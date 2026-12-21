import type React from 'react'

export type ArticleRefMode = 'quote' | 'summary'

export type PluginRefPick = any

export interface HostAssetSource {
  id: string
  name: string
  kind: string
  provider?: string
  read_only?: boolean
  upload_prefix?: string
  bucket?: string
  endpoint?: string
}

export interface NotesHostIntegrations {
  // Optional TipTap extensions contributed by host modules (MarketBlock, PluginBlock, PluginChip, WarningBlock, CollectBlock).
  extraExtensions?: () => any[]
  // Optional dynamic slash command items from host plugins.
  pluginSlashItems?: (onPick: (editor: any, range: any, pick: PluginRefPick) => void) => any[]
  // Picker modals/panels rendered inside BlockEditor when the corresponding host module is installed.
  ArticlePickerPanel?: React.ComponentType<any>
  MarketPickerPanel?: React.ComponentType<any>
  CollectPickerPanel?: React.ComponentType<any>
  PluginRefPicker?: React.ComponentType<any>
  AssetPickerModal?: React.ComponentType<any>
  WarningEditorModal?: React.ComponentType<any>
  // Static/preview card renderers used in NotePage read-only view.
  WarningBlockCard?: React.ComponentType<any>
  CollectBlockCard?: React.ComponentType<any>
  MarketCard?: React.ComponentType<any>
  SnapshotCard?: React.ComponentType<any>
  decodeSnapshot?: (raw: string) => any
  refreshPluginSnapshots?: () => Promise<void>
  // Toolbar & settings integrations.
  GenerateCardsModal?: React.ComponentType<any>
  listAssetSources?: () => Promise<HostAssetSource[]>
  // Optional lightweight cross-module APIs used by BlockEditor slash actions.
  warningsApi?: {
    remove?: (id: string, purge?: boolean) => Promise<any>
    detach?: (id: string) => Promise<any>
  }
  collectApi?: {
    create?: (payload: any) => Promise<any>
  }
  openCollectItem?: (id: string) => void
  // Loads the editor-only integrations (TipTap extensions, pickers, block cards) on demand, so the host's
  // entry chunk does not carry TipTap. Awaited by ensureNotesEditorIntegrations() before the editor or note
  // page renders.
  loadEditorIntegrations?: () => Promise<Partial<NotesHostIntegrations>>
}

let integrations: NotesHostIntegrations = {}

export function configureNotesIntegrations(next: NotesHostIntegrations) {
  integrations = { ...integrations, ...next }
}

export function getNotesIntegrations(): NotesHostIntegrations {
  return integrations
}

let editorIntegrations: Promise<void> | null = null

/** Resolves once the host's editor-only integrations are loaded and merged (at once when there are none). */
export function ensureNotesEditorIntegrations(): Promise<void> {
  if (!editorIntegrations) {
    const load = integrations.loadEditorIntegrations
    editorIntegrations = load
      ? load().then(
          (more) => configureNotesIntegrations(more),
          (err) => {
            editorIntegrations = null
            throw err
          },
        )
      : Promise.resolve()
  }
  return editorIntegrations
}

/** Imports a module that renders note content, after the editor integrations it relies on. */
export function withNotesEditorIntegrations<T>(load: () => Promise<T>): () => Promise<T> {
  return () => Promise.all([load(), ensureNotesEditorIntegrations()]).then(([m]) => m)
}
