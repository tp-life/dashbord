import React from 'react'
import { FolderGit2 } from 'lucide-react'
import type { WorkbenchModuleContext, WorkbenchModuleUI } from '@workbench/sdk'
import { bindProjectsContext } from './runtime'

export { configureProjectsRuntime, bindProjectsContext, dispatchProjectsLiveEvent } from './runtime'
export type { ProjectsHostRuntime } from './runtime'
export { configureProjectsIntegrations, getProjectsIntegrations } from './integrations'
export type { ProjectsHostIntegrations, LocalSettings } from './integrations'
export { ProjectsModule } from './ProjectsModule'
export { ProjectsSettingsPane } from './SettingsPane'
export { DevOverviewSection } from './DevOverviewSection'
export { TaskDialog } from './PlanDialogs'
export { planApi, projectsApi, isOverdue, STATUS_LABEL, taskInput } from './api'

export const projectsWorkbenchModule: WorkbenchModuleUI = {
  id: 'projects',
  title: '项目',
  icon: 'FolderGit2',
  iconComponent: FolderGit2,
  lazyPage: () => import('./ProjectsWorkbenchPage'),
  commands: [
    {
      id: 'projects.open',
      title: '打开项目管理',
      sub: '管理本地代码仓库、Git 协作、脚本与计划任务',
      run: (ctx) => ctx.navigate({ module: 'projects' }),
    },
  ],
  HomeWidgets: {
    projects: ({ ctx }: { ctx: WorkbenchModuleContext; span: number }) => {
      bindProjectsContext(ctx)
      return (
        <div
          className="ui-card"
          style={{ padding: 16, cursor: 'pointer' }}
          onClick={() => ctx.navigate({ module: 'projects' })}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, fontWeight: 600, fontSize: 14 }}>
            <FolderGit2 size={16} />
            <span>项目</span>
          </div>
          <div style={{ marginTop: 8, fontSize: 12.5, color: 'var(--color-muted)' }}>
            点击查看本地 Git 仓库、脚本与里程碑看板
          </div>
        </div>
      )
    },
  },
}

export default projectsWorkbenchModule
