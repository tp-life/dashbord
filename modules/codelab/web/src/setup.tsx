/** 源码阅读通过宿主能力提供阅读器入口，定位时只接收项目标识及提交中的位置。 */
import { useState } from 'react'
import { shellApi } from '@workbench/shell'
import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { CodelabFrontendCapabilities as Caps } from './contract'
import { codelabManifest } from './manifest'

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

/** 接收 repo（本机仓库标识）、target（文件定位）和 close（宿主关闭函数），返回独立阅读页。阅读状态和错误仍由阅读器管理。 */
function ProjectReader({ repo, target, close }: { repo: string; target: Caps['codelab.open_project_file.v1']['req']; close: () => void }) {
  const [rev, setRev] = useState(0)
  return <div className="h-[85vh] w-[90vw] max-w-full overflow-auto bg-surface">
    <RepoReader repoId={repo} start={{ file: target.file, line: target.line }} rev={rev} onBack={close} onReload={() => setRev(value => value + 1)} />
  </div>
}

/** 接收 ctx（宿主模块上下文），返回注销函数。能力注册失败由宿主报告，定位失败不创建新仓库。 */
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
  /** 接收 req（项目源码位置）和 meta（宿主认证的调用者），返回是否打开。权限或版本失效时拒绝，不回传仓库和路径。 */
  async function openProjectFile(req: Caps['codelab.open_project_file.v1']['req'], meta: { callerId: string }) {
    if (meta.callerId !== 'projects') throw new Error('无权打开项目源码')
    const target = { project_id: req.project_id, file: req.file, head: req.head, line: req.line }
    const reply = await shellApi<{ repo_id: string }>('/api/codelab/project-reader', { method: 'POST', body: JSON.stringify(target) })
    if (!reply.repo_id || codelabCtx !== ctx) return { opened: false }
    ctx.ui.openModal({
      title: '源码阅读',
      render: ({ close }) => <ProjectReader repo={reply.repo_id} target={target} close={close} />,
    })
    return { opened: true }
  }
  const cleanups: CleanupFn[] = [
    ctx.capabilities.provide('codelab.open_project_file.v1', openProjectFile),
    ...(codelabManifest.slots || []).map((s) => ctx.slots.declareSlot(s)),
    provide('codelab.add_repo.v1', async ({ remote_url, auto_clone, note }) => {
      const { codelabApi } = await import('./api')
      const r = await codelabApi.addRepo({ remote_url, auto_clone })
      // 备注作为已有的源码批注同步。重复导入时核对内容，不覆盖已编辑的阅读笔记。
      if (note?.trim()) {
        const content = 'GitHub Star 备注\n' + note.trim()
        const marks = r.existed ? (await codelabApi.getRepo(r.repo.id)).marks : []
        if (!marks?.some(m => m.content === content)) {
          await codelabApi.saveMark(r.repo.id, { file: 'README.md', line: 1, kind: 'note', content })
        }
      }
      return { existed: !!r.existed, repo_id: r.repo.id }
    }),
    provide('codelab.list_repos.v1', async () => {
      const { codelabApi } = await import('./api')
      const r = await codelabApi.listRepos()
      return { items: (r.items || []) as unknown as Caps['codelab.list_repos.v1']['res']['items'] }
    }),
    view('codelab.repos', 'repos', '源码仓库', (p) => <ReposOverview {...p} />),
    view('codelab.recommended', 'recommended', '推荐仓库', (p) => <RecommendedView onAdded={p.onAdded} />),
    view('codelab.reader', 'reader', '源码阅读', (p) => <RepoReader repoId={p.repoId} onResearch={p.onResearch} start={p.start} rev={p.rev} onBack={p.onBack} onReload={p.onReload} />),
  ]
  return () => {
    cleanups.forEach((fn) => fn())
    codelabCtx = null
  }
}

/** 源码视图通过宿主插槽获得导航参数，宿主不提供学习模块的内部状态。 */
type PracticeCodelabPayload =
  | { view: 'repos'; rev: number; addOpen: boolean; onOpenAdd: () => void; onCloseAdd: () => void; onOpen: (id: string) => void; onOpenSettings: () => void; onReload: () => void }
  | { view: 'recommended'; onAdded: (repo: { id: string; cloned?: boolean }) => void }
  | { view: 'reader'; repoId: string; onResearch?: (point: { file: string; symbol: string }) => void; start?: { file: string; line?: number }; rev: number; onBack: () => void; onReload: () => void }
