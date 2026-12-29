import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { ProjectsNavPayload } from './projectPorts'
import type { DeployFrontendCapabilities as Caps } from './contract'

/** 部署通过宿主插槽贡献导航。项目模块未安装时仅注册本模块的公开能力。 */

const DeployNavSection = lazyComponent(() => import('./NavSection').then((m) => m.DeployNavSection))

let deployCtx: WorkbenchModuleContext | null = null

/** 无参数，返回当前宿主上下文，尚未装配时返回空值，无异常。 */
export function getDeployContext(): WorkbenchModuleContext | null {
  return deployCtx
}

/** 接收宿主上下文，返回卸载贡献和能力的清理函数，注册异常交由宿主处理。 */
export function setupDeploy(ctx: WorkbenchModuleContext): CleanupFn {
  deployCtx = ctx
  const provide = <K extends keyof Caps>(id: K, fn: (req: Caps[K]['req']) => Promise<Caps[K]['res']>) =>
    ctx.capabilities.provide<Caps[K]['req'], Caps[K]['res']>(id, fn as any)
  const cleanups: CleanupFn[] = [
    ctx.slots.contributePanel<ProjectsNavPayload>({
      id: 'deploy.nav',
      contributorId: 'deploy',
      target: 'projects.nav.sections',
      title: '部署',
      order: 10,
      render: DeployNavSection,
    }),
    provide('deploy.pick_path.v1', ({ initial_path, allow_file, title }) =>
      new Promise((resolve) => {
        let path: string | null = null
        void import('./CapabilityDialogs').then(({ PickPathDialog }) =>
          ctx.ui.openModal({
            title: title || '选择本机目录',
            chromeless: true,
            onClose: () => resolve({ path }),
            render: ({ close }) => (
              <PickPathDialog
                initialPath={initial_path}
                allowFile={allow_file}
                title={title}
                onClose={close}
                onPick={(p) => {
                  path = p
                  close()
                }}
              />
            ),
          }),
        )
      }),
    ),
    provide('deploy.open_service_editor.v1', () =>
      new Promise((resolve) => {
        let id: string | null = null
        void import('./CapabilityDialogs').then(({ CreateServiceDialog }) =>
          ctx.ui.openModal({
            title: '新建服务',
            chromeless: true,
            onClose: () => resolve({ project_id: id }),
            render: ({ close }) => (
              <CreateServiceDialog
                onClose={close}
                onCreated={(pid) => {
                  id = pid
                  close()
                }}
              />
            ),
          }),
        )
      }),
    ),
    provide('deploy.open_hosts.v1', async ({ request }) => {
      const { openDeployHost } = await import('./runtime')
      openDeployHost(request as any)
      return {}
    }),
    provide('deploy.show_host.v1', async ({ host_id, name }) => {
      const { isLocalHost, openDeployHost, openLink } = await import('./runtime')
      if (isLocalHost(host_id)) openLink({ module: 'local' })
      else openDeployHost({ kind: 'show', query: name, hostId: host_id })
      return {}
    }),
  ]
  return () => {
    cleanups.forEach((fn) => fn())
    deployCtx = null
  }
}
