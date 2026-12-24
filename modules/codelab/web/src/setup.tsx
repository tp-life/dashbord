import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { PracticeCodelabPayload } from '@workbench-modules/practice/contract'
import type { CodelabFrontendCapabilities as Caps } from './contract'

/*
 * 源码's frontend registration: the capabilities other modules call (Star 管理 adds a repo, 学习 lists
 * repos), its views inside 学习 (practice.codelab.views), and the slot a Mermaid renderer fills
 * (codelab.diagram.renderers). The views load with the page that shows them.
 */

const ReposOverview = lazyComponent(() => import('./ReposOverview').then((m) => m.ReposOverview))
const RecommendedView = lazyComponent(() => import('./RecommendedView').then((m) => m.RecommendedView))
// Code highlighting loads with the reader, the only view that highlights.
const RepoReader = lazyComponent(() =>
  Promise.all([import('./RepoReader'), import('./highlightLines'), import('./runtime')]).then(([m, hl, rt]) => {
    rt.setHighlighter(hl)
    return m.RepoReader
  }),
)

let codelabCtx: WorkbenchModuleContext | null = null

/** codelab's module context (null outside a v2 shell). */
export function getCodelabContext(): WorkbenchModuleContext | null {
  return codelabCtx
}

export function setupCodelab(ctx: WorkbenchModuleContext): CleanupFn {
  codelabCtx = ctx
  const provide = <K extends keyof Caps>(id: K, fn: (req: Caps[K]['req']) => Promise<Caps[K]['res']>) =>
    ctx.capabilities.provide<Caps[K]['req'], Caps[K]['res']>(id, fn as any)
  const view = (id: string, v: PracticeCodelabPayload['view'], title: string, render: (p: any) => any) =>
    ctx.slots.contributePanel<PracticeCodelabPayload>({
      id,
      contributorId: 'codelab',
      target: 'practice.codelab.views',
      title,
      when: (p) => p.view === v,
      render: ({ payload }) => render(payload),
    })
  const cleanups: CleanupFn[] = [
    ctx.slots.declareSlot({ id: 'codelab.diagram.renderers', kind: 'panel', title: 'Mermaid 渲染', description: '源码架构地图等处的 Mermaid 图（由笔记等模块提供渲染器）' }),
    provide('codelab.add_repo.v1', async ({ remote_url, auto_clone }) => {
      const { codelabApi } = await import('./api')
      const r = await codelabApi.addRepo({ remote_url, auto_clone })
      return { existed: !!r.existed, repo_id: r.repo.id }
    }),
    provide('codelab.list_repos.v1', async () => {
      const { codelabApi } = await import('./api')
      const r = await codelabApi.listRepos()
      return { items: (r.items || []) as unknown as Caps['codelab.list_repos.v1']['res']['items'] }
    }),
    view('codelab.repos', 'repos', '源码仓库', (p) => <ReposOverview {...p} />),
    view('codelab.recommended', 'recommended', '推荐仓库', (p) => <RecommendedView onAdded={p.onAdded} />),
    view('codelab.reader', 'reader', '源码阅读', (p) => <RepoReader repoId={p.repoId} start={p.start} rev={p.rev} onBack={p.onBack} onReload={p.onReload} />),
  ]
  return () => {
    cleanups.forEach((fn) => fn())
    codelabCtx = null
  }
}
