import { assetsMeta } from './meta'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { AssetsOverviewWidget, AssetsRecentWidget } from './Widgets'

export { AssetsModule } from './AssetsModule'
export { AssetPickerModal } from './AssetPickerModal'
export { ProjectAssetsCard } from './ProjectAssetsCard'
export { SaveFromCollectModal } from './SaveFromCollectModal'
export { AssetsOverviewWidget, AssetsRecentWidget } from './Widgets'
export * from './api'

export const assetsWorkbenchModule: WorkbenchModuleUI = {
  ...assetsMeta,
  lazyPage: () => import('./AssetsWorkbenchPage'),
  HomeWidgets: {
    'assets-recent': () => <AssetsRecentWidget active={true} />,
    'assets-overview': () => <AssetsOverviewWidget active={true} />,
  },
}

export default assetsWorkbenchModule
