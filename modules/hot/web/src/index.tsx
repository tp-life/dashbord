import React from 'react'
import { Flame } from 'lucide-react'
import type { WorkbenchModuleContext, WorkbenchModuleUI } from '@workbench/sdk'
import { bindHotContext } from './runtime'
import { HotRisingWidget } from './HotModule'

export { configureHotRuntime, bindHotContext, dispatchHotLiveEvent } from './runtime'
export type { HotHostRuntime } from './runtime'
export { configureHotIntegrations, getHotIntegrations } from './integrations'
export type { HotHostIntegrations } from './integrations'
export { HotModule, HotRisingWidget } from './HotModule'
export { HotSettingsPane } from './SettingsPane'
export { hotApi } from './api'
export type { HotItem, HotListItem, SparkPoint, HotCluster, HotAggregate, HotSourceView, HotSourceConfig, HotKeyword, HotSettings, HotAIEntry, HotHistoryEntry } from './api'

export const hotWorkbenchModule: WorkbenchModuleUI = {
  id: 'hot',
  title: '热点',
  icon: 'Flame',
  iconComponent: Flame,
  lazyPage: () => import('./HotWorkbenchPage'),
  commands: [
    {
      id: 'hot.open',
      title: '打开热点雷达',
      sub: '查看多平台聚合趋势、分源榜单与 AI 解读',
      run: (ctx) => ctx.navigate({ module: 'hot' }),
    },
  ],
  HomeWidgets: {
    'hot-rising': ({ ctx }: { ctx: WorkbenchModuleContext; span: number }) => {
      bindHotContext(ctx)
      return <HotRisingWidget active={true} />
    },
  },
}

export default hotWorkbenchModule
