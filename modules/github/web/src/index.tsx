import { Star } from 'lucide-react'
import { githubMeta } from './meta'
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
  ...githubMeta,
  lazyPage: () => import('./GitHubWorkbenchPage'),
  HomeWidgets: {
    'github-inbox': () => <GitHubInboxWidget active={true} />,
  },
}

export default githubWorkbenchModule
