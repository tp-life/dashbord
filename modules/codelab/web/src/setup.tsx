import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import type { CodelabFrontendCapabilities as Caps } from './contract'

/** 源码's frontend registration: the capabilities other modules call (Star 管理 adds a repo). */
export function setupCodelab(ctx: WorkbenchModuleContext): CleanupFn {
  type Add = Caps['codelab.add_repo.v1']
  return ctx.capabilities.provide<Add['req'], Add['res']>('codelab.add_repo.v1', async ({ remote_url, auto_clone }) => {
    const { codelabApi } = await import('./api')
    const r = await codelabApi.addRepo({ remote_url, auto_clone })
    return { existed: !!r.existed, repo_id: r.repo.id }
  })
}
