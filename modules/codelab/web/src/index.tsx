import React from 'react'
import { Code2 } from 'lucide-react'
import type { WorkbenchModuleContext, WorkbenchModuleUI } from '@workbench/sdk'
import { bindCodelabContext } from './runtime'
import { CodelabReadingWidget } from './CodelabReadingWidget'

export { configureCodelabRuntime, bindCodelabContext, dispatchCodelabLiveEvent } from './runtime'
export type { CodelabHostRuntime } from './runtime'
export { ReposOverview } from './ReposOverview'
export { RecommendedView } from './RecommendedView'
export { RepoReader } from './RepoReader'
export { CodelabReadingWidget } from './CodelabReadingWidget'
export { CodelabSettingsPane } from './SettingsPane'
export * from './api'

export const codelabWorkbenchModule: WorkbenchModuleUI = {
  id: 'codelab',
  title: '源码阅读',
  icon: 'Code2',
  iconComponent: Code2,
  lazyPage: () => import('./CodelabWorkbenchPage'),
  commands: [
    {
      id: 'codelab.open',
      title: '打开源码阅读',
      sub: '浏览 Git 仓库架构地图、阅读路线、代码跳转与 AI 伴读',
      run: (ctx) => ctx.navigate({ module: 'codelab' }),
    },
  ],
  HomeWidgets: {
    'codelab-reading': ({ ctx }: { ctx: WorkbenchModuleContext; span: number }) => {
      bindCodelabContext(ctx)
      return <CodelabReadingWidget active={true} />
    },
  },
}

export default codelabWorkbenchModule
