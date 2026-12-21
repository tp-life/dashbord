import React from 'react'
import { Image } from 'lucide-react'
import type { WorkbenchModuleContext, WorkbenchModuleUI } from '@workbench/sdk'
import { bindAssetsContext } from './runtime'
import { AssetsOverviewWidget, AssetsRecentWidget } from './Widgets'

export { configureAssetsRuntime, bindAssetsContext, dispatchAssetsLiveEvent } from './runtime'
export type { AssetsHostRuntime } from './runtime'
export { AssetsModule } from './AssetsModule'
export { AssetPickerModal } from './AssetPickerModal'
export { ProjectAssetsCard } from './ProjectAssetsCard'
export { SaveFromCollectModal } from './SaveFromCollectModal'
export { AssetsOverviewWidget, AssetsRecentWidget } from './Widgets'
export * from './api'

export const assetsWorkbenchModule: WorkbenchModuleUI = {
  id: 'assets',
  title: '素材中心',
  icon: 'Image',
  iconComponent: Image,
  lazyPage: () => import('./AssetsWorkbenchPage'),
  commands: [
    {
      id: 'assets.open',
      title: '打开素材中心',
      sub: '管理多 OSS 与本机多媒体素材、标签检索与项目素材包',
      run: (ctx) => ctx.navigate({ module: 'assets' }),
    },
  ],
  HomeWidgets: {
    'assets-recent': ({ ctx }: { ctx: WorkbenchModuleContext; span: number }) => {
      bindAssetsContext(ctx)
      return <AssetsRecentWidget active={true} />
    },
    'assets-overview': ({ ctx }: { ctx: WorkbenchModuleContext; span: number }) => {
      bindAssetsContext(ctx)
      return <AssetsOverviewWidget active={true} />
    },
  },
}

export default assetsWorkbenchModule
