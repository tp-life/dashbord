import { codelabMeta } from './meta'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { CodelabReadingWidget } from './CodelabReadingWidget'

export { configureCodelabIntegrations, type CodelabIntegrations } from './runtime'
export { ReposOverview } from './ReposOverview'
export { RecommendedView } from './RecommendedView'
export { RepoReader } from './RepoReader'
export { CodelabReadingWidget } from './CodelabReadingWidget'
export { CodelabSettingsPane } from './SettingsPane'
export * from './api'

export const codelabWorkbenchModule: WorkbenchModuleUI = {
  ...codelabMeta,
  lazyPage: () => import('./CodelabWorkbenchPage'),
  HomeWidgets: {
    'codelab-reading': () => <CodelabReadingWidget active={true} />,
  },
}

export default codelabWorkbenchModule
