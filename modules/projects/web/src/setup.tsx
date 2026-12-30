import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { openLink, shellApi } from '@workbench/shell'
import type { ProjectsFrontendCapabilities as Caps } from './contract'
import { deploymentConfigHandlers } from './deploymentConfig'
import { scriptSuggestions } from './scriptSuggestions'
import { projectsManifest } from './manifest'

/** 项目负责注册自身能力与插槽。研发概览由本模块直接渲染，其他贡献者缺失不影响默认页面。 */
let projectsCtx: WorkbenchModuleContext | null = null

/** 无参数，返回当前宿主上下文，卸载后返回空值，无异常。 */
export function getProjectsContext(): WorkbenchModuleContext | null {
  return projectsCtx
}

/** 接收宿主上下文，返回注销所有项目插槽与能力的清理函数，注册失败交由宿主隔离。 */
export function setupProjects(ctx: WorkbenchModuleContext): CleanupFn {
  projectsCtx = ctx
  const deployment = deploymentConfigHandlers(shellApi)
  const provide = <K extends keyof Caps>(id: K, fn: (req: Caps[K]['req']) => Caps[K]['res'] | Promise<Caps[K]['res']>) =>
    ctx.capabilities.provide<Caps[K]['req'], Caps[K]['res']>(id, fn as any)
  const cleanups: CleanupFn[] = [
    ...(projectsManifest.slots || []).map((s) => ctx.slots.declareSlot(s)),
    // 表单可能含凭据，保留宿主传来的调用者信息，由处理函数先检查身份再请求项目数据。
    ctx.capabilities.provide('projects.list_deployment_configs.v1', deployment.list),
    ctx.capabilities.provide('projects.save_deployment_config.v1', deployment.save),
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
      // 公开能力只传递目标，调用者不能代用户确认终端授权。
      if (o.kind === 'terminal') {
        if (!await openApi.terminal(project_id, undefined, path)) return { opened: false }
      } else await openApi.open(project_id, o.id, path)
      return { opened: true, opener_name: o.name }
    }),
    provide('projects.mark_deployable.v1', async ({ project_id }) => {
      const { projectsApi } = await import('./api')
      await projectsApi.meta(project_id, { kind: 'deploy' })
      return {}
    }),
    // 延迟加载脚本接口，接收 id（string）并返回异步脚本列表，请求失败由本机运行弹窗降级。
    ctx.capabilities.provide('projects.list_scripts.v1', scriptSuggestions(async (id) => {
      const { scriptsApi } = await import('./api')
      return scriptsApi.list(id, 'suggestions')
    })),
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
  ]
  return () => {
    cleanups.forEach((fn) => fn())
    projectsCtx = null
  }
}
