import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'

/*
 * Star 管理's frontend registration: it only calls other modules (源码 codelab.add_repo.v1, 项目
 * projects.import_remote.v1 / open_clone_dialog.v1 / render_readme.v1), so it just keeps its context.
 */

let githubCtx: WorkbenchModuleContext | null = null

export function getGitHubContext(): WorkbenchModuleContext | null {
  return githubCtx
}

export function setupGitHub(ctx: WorkbenchModuleContext): CleanupFn {
  githubCtx = ctx
  return () => {
    githubCtx = null
  }
}
