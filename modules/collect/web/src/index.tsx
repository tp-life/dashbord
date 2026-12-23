import { collectMeta } from './meta'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { CollectRecentWidget, CollectReviewWidget } from './Widgets'

export { configureCollectIntegrations, type CollectIntegrations } from './runtime'
export { CollectModule } from './CollectModule'
export { CollectHost } from './Host'
export { CollectButton, TrackCollectButton } from './Button'
export { CollectRecentWidget, CollectReviewWidget } from './Widgets'
export { CollectSettingsPane } from './SettingsPane'
export { ExtensionAccess } from './ExtensionAccess'
export { SnapshotReader } from './SnapshotReader'
export * from './api'

export const collectWorkbenchModule: WorkbenchModuleUI = {
  ...collectMeta,
  lazyPage: () => import('./CollectWorkbenchPage'),
  HomeWidgets: {
    'collect-recent': () => <CollectRecentWidget active={true} />,
    'collect-review': () => <CollectReviewWidget active={true} />,
  },
}

export default collectWorkbenchModule
