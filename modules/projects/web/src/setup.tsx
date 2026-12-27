import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { openLink } from '@workbench/shell'
import { lazyComponent } from '@workbench/ui'
import type { ProjectsFrontendCapabilities as Caps, ProjectsOverviewPayload } from './contract'
import { projectsManifest } from './manifest'

/*
 * 项目's frontend registration (Phase 3C/3D): the panel slots other modules fill (部署 / 本机 sidebar
 * sections, the 概览 page, a project's cards and panels), and the capabilities other modules call
 * instead of importing projects (Star 管理 imports / clones / renders READMEs; 部署 opens a project
 * directory; 本机服务 lists its scripts; 日程 edits a task). Heavy pieces load on first use.
 */

const DevOverviewSection = lazyComponent(() => import('./DevOverviewSection').then((m) => m.DevOverviewSection))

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
    ...(projectsManifest.slots || []).map((s) => ctx.slots.declareSlot(s)),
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
    provide('projects.open_local.v1', async ({ project_id, opener, kind, path }) => {
      const { openApi } = await import('./api')
      const { openers } = await openApi.openers()
      const o = (openers || []).find((x) => (opener ? x.id === opener : x.kind === kind))
      if (!o) return { opened: false }
      await openApi.open(project_id, o.id, path)
      return { opened: true, opener_name: o.name }
    }),
    provide('projects.mark_deployable.v1', async ({ project_id }) => {
      const { projectsApi } = await import('./api')
      await projectsApi.meta(project_id, { kind: 'deploy' })
      return {}
    }),
    provide('projects.list_scripts.v1', async ({ project_id }) => {
      const { scriptsApi } = await import('./api')
      const r = await scriptsApi.list(project_id)
      return { scripts: r.scripts || [], run_targets: r.run_targets || [] }
    }),
    // The full task editor (milestones, priority, reminders) for 日程's calendar and todo views.
    provide('projects.open_task_editor.v1', async ({ project_id, project_name, task }) => {
      if (!project_id || !task) return { saved: false }
      const [{ planApi }, { TaskDialog }] = await Promise.all([import('./api'), import('./PlanDialogs')])
      const milestones = await planApi.get(project_id).then((p) => p.milestones || [], () => [])
      return new Promise<{ saved: boolean }>((resolve) => {
        let saved = false
        ctx.ui.openModal({
          title: '编辑任务',
          chromeless: true,
          onClose: () => resolve({ saved }),
          render: ({ close }) => (
            <TaskDialog
              projectId={project_id}
              projectName={project_name}
              task={task as any}
              milestones={milestones}
              onOpenProject={() => {
                close()
                openLink({ module: 'projects', tab: project_id, ref: `task:${String(task.id)}` })
              }}
              onClose={close}
              onSaved={() => {
                saved = true
                close()
              }}
            />
          ),
        })
      })
    }),
    // projects' own section of the 概览 page (recent activity, dirty repositories…).
    ctx.slots.contributePanel<ProjectsOverviewPayload>({
      id: 'projects.dev-overview',
      contributorId: 'projects',
      target: 'projects.overview.sections',
      title: '开发概览',
      order: 10,
      render: ({ payload }) => <DevOverviewSection onOpenProject={payload.openProject} onOpenProjects={payload.openProjects} />,
    }),
  ]
  return () => {
    cleanups.forEach((fn) => fn())
    projectsCtx = null
  }
}
