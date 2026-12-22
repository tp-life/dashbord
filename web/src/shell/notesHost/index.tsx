import { configureNotesIntegrations } from '@workbench-modules/notes/integrations'
import { assetsApi } from '@workbench-modules/assets/api'
import { collectApi, openCollectItem } from '@workbench-modules/collect/api'
import { warningsApi } from '@workbench-modules/warnings/api'
import { decodeSnapshot, SnapshotCard } from '@workbench/shell'
import { refreshPluginSnapshots } from '@workbench/shell'

let installed = false

export function installFlagshipNotesHost() {
  if (installed) return
  installed = true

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
}

installFlagshipNotesHost()
