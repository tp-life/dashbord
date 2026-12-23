import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import type { ProjectsFrontendCapabilities as Caps, ProjectsSlotId } from './contract'

/*
 * 项目's frontend registration (Phase 3C/3D): the panel slots other modules fill in a project's page,
 * and the capabilities Star 管理 calls instead of importing projects (import a starred repo, clone it,
 * render its README). Heavy pieces load on first use.
 */

const SLOTS: { id: ProjectsSlotId; title: string; description: string }[] = [
  { id: 'projects.overview.sections', title: '项目概览卡片', description: '项目概览网格中由其他模块提供的卡片（日程的近期安排等）' },
  { id: 'projects.detail.panels', title: '项目详情面板', description: '项目概览下方由其他模块提供的整行面板（素材等）' },
  { id: 'projects.plan.sections', title: '项目计划附加区', description: '项目计划看板下方由其他模块提供的区块（关联的个人待办等）' },
]

let projectsCtx: WorkbenchModuleContext | null = null

/** projects' module context (null outside a v2 shell): capabilities for code outside React hooks. */
export function getProjectsContext(): WorkbenchModuleContext | null {
  return projectsCtx
}

export function setupProjects(ctx: WorkbenchModuleContext): CleanupFn {
  projectsCtx = ctx
  const provide = <K extends keyof Caps>(id: K, fn: (req: Caps[K]['req']) => Caps[K]['res'] | Promise<Caps[K]['res']>) =>
    ctx.capabilities.provide<Caps[K]['req'], Caps[K]['res']>(id, fn as any)
  const cleanups: CleanupFn[] = [
    ...SLOTS.map((s) => ctx.slots.declareSlot({ ...s, kind: 'panel' })),
    provide('projects.import_remote.v1', async (req) => {
      const { remoteApi } = await import('./api')
      return (await remoteApi.import(req as any)) as Caps['projects.import_remote.v1']['res']
    }),
    provide(
      'projects.open_clone_dialog.v1',
      async ({ project }) =>
        new Promise<{ cloned: boolean }>((resolve) => {
          let cloned = false
          void import('./CloneProjectDialog').then(({ CloneProjectDialog }) =>
            ctx.ui.openModal({
              title: '克隆项目',
              chromeless: true,
              onClose: () => resolve({ cloned }),
              render: ({ close }) => (
                <CloneProjectDialog
                  project={project as any}
                  onClose={close}
                  onCloned={() => {
                    cloned = true
                    close()
                  }}
                />
              ),
            }),
          )
        }),
    ),
    provide('projects.render_readme.v1', async ({ repo, readme }) => {
      const { buildReadmeHtml } = await import('./ReadmeCard')
      return { html: buildReadmeHtml(repo, readme as any) }
    }),
  ]
  return () => {
    cleanups.forEach((fn) => fn())
    projectsCtx = null
  }
}
