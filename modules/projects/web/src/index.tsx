import { projectsMeta } from './meta'
import type { WorkbenchModuleUI } from '@workbench/sdk'

export { configureProjectsIntegrations, getProjectsIntegrations } from './integrations'
export type { ProjectsHostIntegrations, LocalSettings } from './integrations'
export { ProjectsModule } from './ProjectsModule'
export { ProjectsSettingsPane } from './SettingsPane'
export { DevOverviewSection } from './DevOverviewSection'
export { TaskDialog } from './PlanDialogs'
export { planApi, projectsApi, isOverdue, STATUS_LABEL, taskInput } from './api'

export const projectsWorkbenchModule: WorkbenchModuleUI = {
  ...projectsMeta,
  lazyPage: () => import('./ProjectsWorkbenchPage'),
}

export default projectsWorkbenchModule
