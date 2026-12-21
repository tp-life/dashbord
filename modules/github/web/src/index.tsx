import React from 'react'
import { Star } from 'lucide-react'
import type { WorkbenchModuleContext, WorkbenchModuleUI } from '@workbench/sdk'
import { bindGitHubContext } from './runtime'
import { GitHubInboxWidget } from './InboxWidget'

export { configureGitHubRuntime, bindGitHubContext, dispatchGitHubLiveEvent } from './runtime'
export type { GitHubHostRuntime } from './runtime'
export { configureGitHubIntegrations, getGitHubIntegrations } from './integrations'
export type { GitHubHostIntegrations } from './integrations'
export { GitHubModule } from './GitHubModule'
export { GitHubInboxWidget } from './InboxWidget'
export { GitHubSettingsPane } from './SettingsPane'
export { githubApi, errText } from './api'
export type { InboxItem, InboxSnapshot, WatchSettings, Star as GitHubStar, StarMeta, StarsResult, StarList, Release } from './api'

export const githubWorkbenchModule: WorkbenchModuleUI = {
  id: 'github',
  title: 'GitHub',
  icon: 'Star',
  iconComponent: Star,
  lazyPage: () => import('./GitHubWorkbenchPage'),
  commands: [
    {
      id: 'github.open',
      title: '打开 GitHub',
      sub: '管理 Star 仓库、自定义标签备注与动态收件箱',
      run: (ctx) => ctx.navigate({ module: 'github' }),
    },
  ],
  HomeWidgets: {
    'github-inbox': ({ ctx }: { ctx: WorkbenchModuleContext; span: number }) => {
      bindGitHubContext(ctx)
      return <GitHubInboxWidget active={true} />
    },
  },
}

export default githubWorkbenchModule
