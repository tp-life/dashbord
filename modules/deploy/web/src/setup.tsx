import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { ProjectsNavPayload } from '@workbench-modules/projects/contract'
import type { DeployFrontendCapabilities as Caps } from './contract'

/*
 * 部署's frontend registration (Phase 3D): its pages (概览, 部署实例, 机器, 初始化脚本, DNS) and each
 * project's 部署 tab are a section of 项目's sidebar (projects.nav.sections), and 项目 reaches its
 * pickers and editors through capabilities. The deploy code loads with the projects page.
 */

const DeployNavSection = lazyComponent(() => import('./NavSection').then((m) => m.DeployNavSection))

let deployCtx: WorkbenchModuleContext | null = null

/** deploy's module context (null outside a v2 shell). */
export function getDeployContext(): WorkbenchModuleContext | null {
  return deployCtx
}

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
