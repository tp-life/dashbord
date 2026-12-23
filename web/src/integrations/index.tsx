import { lazy } from 'react'
import { lazyComponent } from '@workbench/ui'
import { configureCodelabIntegrations } from '@workbench-modules/codelab/runtime'
import { codelabApi } from '@workbench-modules/codelab/api'
import { configureCollectIntegrations } from '@workbench-modules/collect/runtime'
import { CollectButton, CollectedMark } from '@workbench-modules/collect/Button'
import { excerptPlain, TagChip, useCollectTags } from '@workbench-modules/collect/tags'
import { collectApi, collectLookup, hostOf, itemTitle, openCollectItem, resolveRSSArticle } from '@workbench-modules/collect/api'
import { configureDeployIntegrations, openDeployHost } from '@workbench-modules/deploy/runtime'
import { configureFrpIntegrations } from '@workbench-modules/frp/runtime'
import { configureGitHubIntegrations } from '@workbench-modules/github/integrations'
import { configureHotIntegrations } from '@workbench-modules/hot/integrations'
import { configureLocalIntegrations } from '@workbench-modules/localsvc/runtime'
import { configurePracticeIntegrations } from '@workbench-modules/practice/runtime'
import { projectsApi, remoteApi } from '@workbench-modules/projects/api'
import { configureRSSIntegrations } from '@workbench-modules/rss/runtime'
import { SELECTION_PROMPTS, useSelectionToolbar } from '@workbench-modules/rss/selection'
import { openArticle, rssApi, videoApi } from '@workbench-modules/rss/api'
import { GenerateCardsModal } from '../components/GenerateCardsModal'
import { useViewLater } from '../shell/later'
import { EXTENSION_SCOPES, extensionScopeLabel } from '../ui/apiTokens'
import './notes'
import './projects'

/*
 * The flagship's cross-module wiring (docs/plans/shell-convergence.md §4.3): each module reaches
 * the modules it works with only through its configureXxxIntegrations seam, and this distribution
 * decides which modules are installed together. Shell services are not wired here: modules take
 * them from @workbench/shell directly. The bigger seams (notes reference cards, the projects
 * controllers and capability host) live in ./notes and ./projects.
 *
 * Heavy pieces load with the page that uses them (load*Integrations below, lazyComponent), not
 * with the entry chunk.
 */

// ---------------------------------------------------------------- 源码 (codelab)

/** Awaited before the repo reader's code loads, the only place that highlights through the runtime. */
function loadCodelabHighlighting(): Promise<void> {
  return import('../components/highlightLines').then(({ highlightLines, languageOfPath }) =>
    configureCodelabIntegrations({ highlightLines: highlightLines as any, languageOfPath }),
  )
}

configureCodelabIntegrations({ GenerateCardsModal })

// ---------------------------------------------------------------- 学习 (practice): the 源码 views

const ReposOverview = lazy(() => import('@workbench-modules/codelab/ReposOverview').then((m) => ({ default: m.ReposOverview })))
const RecommendedView = lazy(() => import('@workbench-modules/codelab/RecommendedView').then((m) => ({ default: m.RecommendedView })))
const RepoReader = lazy(() =>
  Promise.all([import('@workbench-modules/codelab/RepoReader'), loadCodelabHighlighting()]).then(([m]) => ({ default: m.RepoReader })),
)

configurePracticeIntegrations({
  codelabApi: codelabApi as any,
  ReposOverview,
  RecommendedView,
  RepoReader,
})

// ---------------------------------------------------------------- 收藏 (collect): assets, practice, reader, books, extension scopes

const SaveFromCollectModal = lazyComponent(() => import('@workbench-modules/assets/SaveFromCollectModal').then((m) => m.SaveFromCollectModal))
const CompanionPanel = lazyComponent(() => import('@workbench-modules/rss/Companion').then((m) => m.CompanionPanel))

configureCollectIntegrations({
  SaveFromCollectModal: SaveFromCollectModal as any,
  GenerateCardsModal,
  CompanionPanel,
  SELECTION_PROMPTS,
  useSelectionToolbar: useSelectionToolbar as any,
  openArticle,
  booksFromCollect: async (itemId: string) => {
    const { booksApi } = await import('@workbench-modules/rss/books/api')
    return booksApi.fromCollect(itemId)
  },
  videoApi,
  rssApi,
  EXTENSION_SCOPES,
  extensionScopeLabel,
})

// ---------------------------------------------------------------- 阅读 (rss): collect, practice, 稍后看, foliate-js

configureRSSIntegrations({
  collectApi: collectApi as any,
  collectLookup,
  openCollectItem,
  resolveRSSArticle,
  hostOf,
  itemTitle,
  excerptPlain,
  useCollectTags,
  CollectButton,
  CollectedMark,
  TagChip,
  GenerateCardsModal,
  useViewLater,
  loadFoliate: async () => {
    await import('../vendor/foliate-js/view.js')
    const { makeBook } = await import('../vendor/foliate-js/view.js')
    const { Overlayer } = await import('../vendor/foliate-js/overlayer.js')
    return { makeBook, Overlayer }
  },
})

// ---------------------------------------------------------------- 热点 (hot)

configureHotIntegrations({ CollectButton, GenerateCardsModal })

// ---------------------------------------------------------------- 部署 (deploy) ↔ 项目, frp ↔ 部署 · 机器, 本机服务 ↔ frp

configureDeployIntegrations({
  markProjectDeployable: async (projectId: string) => {
    await projectsApi.meta(projectId, { kind: 'deploy' })
  },
})

configureFrpIntegrations({ openDeployHost: openDeployHost as any })

const QuickExposeModal = lazyComponent(() => import('@workbench-modules/frp/QuickExposeModal').then((m) => m.QuickExposeModal))
configureLocalIntegrations({ QuickExposeModal })

// ---------------------------------------------------------------- Star 管理 (github): projects, codelab

/**
 * The Markdown and README rendering (marked, DOMPurify, highlight.js) and the clone dialog, which only the
 * GitHub page uses: handed over while that page's chunk loads (see PAGES in App.tsx), not with the entry chunk.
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

export { ProjectsCapabilityHost } from './projects/ProjectsCapabilityHost'
