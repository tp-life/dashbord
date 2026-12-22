import React from 'react'
import { Bookmark } from 'lucide-react'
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
  id: 'collect',
  title: '收藏',
  icon: 'Bookmark',
  iconComponent: Bookmark,
  lazyPage: () => import('./CollectWorkbenchPage'),
  commands: [
    {
      id: 'collect.open',
      title: '打开收藏夹',
      sub: '浏览链接、摘抄、音视频、文件收藏与网页快照',
      run: (ctx) => ctx.navigate({ module: 'collect' }),
    },
  ],
  HomeWidgets: {
    'collect-recent': () => <CollectRecentWidget active={true} />,
    'collect-review': () => <CollectReviewWidget active={true} />,
  },
}

export default collectWorkbenchModule
