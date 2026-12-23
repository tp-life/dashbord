import { practiceMeta } from './meta'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { PracticeTodayWidget } from './PracticeTodayWidget'

export { configurePracticeIntegrations, type PracticeIntegrations } from './runtime'
export { PracticeModule } from './PracticeModule'
export { PracticeTodayWidget } from './PracticeTodayWidget'
export { PracticeSettingsPane } from './SettingsPane'
export * from './api'

export const practiceWorkbenchModule: WorkbenchModuleUI = {
  ...practiceMeta,
  lazyPage: () => import('./PracticeWorkbenchPage'),
  HomeWidgets: {
    'practice-today': () => <PracticeTodayWidget active={true} />,
  },
}

export default practiceWorkbenchModule
