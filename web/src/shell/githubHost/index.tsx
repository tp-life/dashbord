import { configureGitHubIntegrations } from '@workbench-modules/github/integrations'
import { remoteApi } from '@workbench-modules/projects/api'
import { codelabApi } from '@workbench-modules/codelab/api'

// Star 管理's cross-module integrations in the flagship (contract v2): shell services come from @workbench/shell.

/**
 * The Markdown and README rendering (marked, DOMPurify, highlight.js) and the clone dialog, which only the
 * GitHub page uses: handed over while that page's chunk loads (see BUILTIN_PAGES in App.tsx), not with the
 * entry chunk.
 */
export function loadGitHubPageIntegrations(): Promise<void> {
  return Promise.all([
    import('@workbench-modules/notes/markdown'),
    import('@workbench-modules/projects/CloneProjectDialog'),
    import('@workbench-modules/projects/ReadmeCard'),
  ]).then(([{ renderMarkdown }, { CloneProjectDialog }, { buildReadmeHtml }]) =>
    configureGitHubIntegrations({
      CloneProjectDialog: CloneProjectDialog as any,
      renderMarkdown,
      buildReadmeHtml: buildReadmeHtml as any,
    }),
  )
}

configureGitHubIntegrations({
  addCodeLabRepo: (opts) => codelabApi.addRepo(opts),
  importRemoteProject: (req) => remoteApi.import(req),
})
