import { hotMeta } from './meta'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { HotRisingWidget } from './HotModule'

export { configureHotIntegrations, getHotIntegrations } from './integrations'
export type { HotHostIntegrations } from './integrations'
export { HotModule, HotRisingWidget } from './HotModule'
export { HotSettingsPane } from './SettingsPane'
export { hotApi } from './api'
export type { HotItem, HotListItem, SparkPoint, HotCluster, HotAggregate, HotSourceView, HotSourceConfig, HotKeyword, HotSettings, HotAIEntry, HotHistoryEntry } from './api'

export const hotWorkbenchModule: WorkbenchModuleUI = {
  ...hotMeta,
  lazyPage: () => import('./HotWorkbenchPage'),
  HomeWidgets: {
    'hot-rising': () => <HotRisingWidget active={true} />,
  },
}

export default hotWorkbenchModule
