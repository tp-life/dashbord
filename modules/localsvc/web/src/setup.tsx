import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { ProjectsNavPayload } from '@workbench-modules/projects/contract'

/*
 * 本机服务's frontend registration (Phase 3D): the 本机 pages and a project's 本机运行 are a section of
 * 项目's sidebar (projects.nav.sections); project scripts come from projects.list_scripts.v1.
 */

const LocalNavSection = lazyComponent(() => import('./NavSection').then((m) => m.LocalNavSection))

let localCtx: WorkbenchModuleContext | null = null

/** localsvc's module context (null outside a v2 shell). */
export function getLocalContext(): WorkbenchModuleContext | null {
  return localCtx
}

export function setupLocal(ctx: WorkbenchModuleContext): CleanupFn {
  localCtx = ctx
  const off = ctx.slots.contributePanel<ProjectsNavPayload>({
    id: 'local.nav',
    contributorId: 'local',
    target: 'projects.nav.sections',
    title: '本机',
    order: 20,
    render: LocalNavSection,
  })
  return () => {
    off()
    localCtx = null
  }
}
