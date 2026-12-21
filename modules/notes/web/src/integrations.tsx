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
}

let integrations: NotesHostIntegrations = {}

export function configureNotesIntegrations(next: NotesHostIntegrations) {
  integrations = { ...integrations, ...next }
}

export function getNotesIntegrations(): NotesHostIntegrations {
  return integrations
}
