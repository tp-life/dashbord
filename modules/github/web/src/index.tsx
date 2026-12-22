import React from 'react'
import { Star } from 'lucide-react'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { GitHubInboxWidget } from './InboxWidget'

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
    'github-inbox': () => <GitHubInboxWidget active={true} />,
  },
}

export default githubWorkbenchModule
