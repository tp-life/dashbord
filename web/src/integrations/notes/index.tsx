import { decodeSnapshot, refreshPluginSnapshots, SnapshotCard } from '@workbench/shell'
import { configureNotesIntegrations } from '@workbench-modules/notes/integrations'
import { assetsApi } from '@workbench-modules/assets/api'
import { collectApi, openCollectItem } from '@workbench-modules/collect/api'
import { warningsApi } from '@workbench-modules/warnings/api'

// 笔记's cross-module integrations: reference cards and pickers (editor.tsx, loaded with the editor), assets, warnings, collect.
configureNotesIntegrations({
  loadEditorIntegrations: () => import('./editor').then((m) => m.editorIntegrations),
  SnapshotCard,
  decodeSnapshot,
  refreshPluginSnapshots,
  listAssetSources: () => assetsApi.listSources(),
  warningsApi,
  collectApi,
  openCollectItem,
})
