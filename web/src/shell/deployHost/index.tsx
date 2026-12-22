import { configureDeployIntegrations } from '@workbench-modules/deploy/runtime'
import { projectsApi } from '@workbench-modules/projects/api'

// 部署's integration with 项目 in the flagship (contract v2): shell services come from @workbench/shell.
configureDeployIntegrations({
  markProjectDeployable: async (projectId: string) => {
    await projectsApi.meta(projectId, { kind: 'deploy' })
  },
})
