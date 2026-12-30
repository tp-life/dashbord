/** 计划和 CI 风险明细只保留当前页，离开风险行即销毁。响应中的跨项目关系不会成为可点击目标。 */
import { useEffect, useState } from 'react'
import { api } from './runtime'
import { riskDetail, type Evidence, type Risk } from './projectRisks'

type Page = { items: Evidence[]; next?: string }
type Group = NonNullable<Risk['group']>
type Open = (id: string, ref?: string) => void

/** 接收 project（当前项目）、group（类别与汇总数）、observed（最近观测时刻）、onOpen（宿主导航）和 refresh（重读汇总）。
 * 返回折叠明细和翻页位置。只记已访问页的锚点，返回上一页时重新读取当前权限下的证据，无持久化写入。
 */
export function PlanRiskDetails({ project, group, observed, onOpen, refresh }: {
  project: string; group: Group; observed: string; onOpen: Open; refresh: () => void
}) {
  const [anchors, setAnchors] = useState<string[]>([])
  const [retry, setRetry] = useState(0)
  const index = anchors.length - 1
  const after = anchors[index]
  const expanded = index >= 0
  return <div className="basis-full text-[12px]">
    <button type="button" className="ui-btn ui-btn-ghost ui-btn-sm" aria-expanded={expanded}
      onClick={() => setAnchors(expanded ? [] : [''])}>
      {expanded ? '收起明细' : '查看全部 ' + group.count + ' 项'}
    </button>
    {expanded && <RiskPage key={JSON.stringify([after, observed, retry])} project={project} group={group} after={after}
      index={index} onOpen={onOpen} refresh={refresh} retry={() => setRetry(value => value + 1)}
      first={() => setAnchors([''])} previous={() => setAnchors(anchors.slice(0, -1))}
      next={id => setAnchors([...anchors, id])} />}
  </div>
}

/** 接收 project、group、after（项目和类别内的起始位置）、index（页号）、onOpen（只读导航）、refresh（刷新汇总）及翻页与重试回调。
 * 返回可见明细、空页或失败提示。切页、刷新和收起会取消请求，旧请求完成时不得回写新页面。
 */
function RiskPage({ project, group, after, index, onOpen, refresh, retry, first, previous, next }: {
  project: string; group: Group; after: string; index: number; onOpen: Open
  refresh: () => void; retry: () => void; first: () => void; previous: () => void; next: (id: string) => void
}) {
  const [page, setPage] = useState<Page | 'changed' | null>()
  const { kind, revision } = group
  const workflow = group.kind === 'ci' ? group.workflow : undefined
  useEffect(() => {
    const controller = new AbortController()
    /** 无参数，返回本轮查询的 Promise。异常只影响展开区域，不删除已有的稍后提醒。 */
    async function load() {
      try {
        const data = await api<Page>('/api/projects-hub/development/risks/details', {
          method: 'POST', body: JSON.stringify({ project, kind, workflow, after, revision }),
          cache: 'no-store', signal: controller.signal, timeoutMs: 15000,
        })
        if (controller.signal.aborted) return
        // 响应归属不一致时整页作废，不能使用其他项目的标识打开当前项目的对象。
        if (!data.items.every(item => item.project_id === project && item.kind === kind &&
          (kind !== 'ci' || (item.workflow === workflow && !item.unverified && /^[1-9][0-9]*$/.test(item.target) &&
            (item.conclusion === 'failure' || item.conclusion === 'timed_out' || item.conclusion === 'startup_failure'))))) {
          setPage(null)
          return
        }
        // 旧服务即使忽略请求中的版本也不能混入当前页。版本不同只提示刷新，下一次展开从首页开始。
        setPage(revision && data.items.some(item => item.revision !== revision) ? 'changed' : data)
      } catch (error) {
        if (!controller.signal.aborted) setPage((error as { status?: number })?.status === 409 ? 'changed' : null)
      }
    }
    void load()
    return () => controller.abort()
  }, [project, kind, workflow, after, revision])
  if (page === undefined) return <p role="status" className="p-2 text-muted">正在核对当前风险…</p>
  if (page === 'changed') return <div role="status" className="p-2 text-muted">这组风险已变化，请刷新后重新展开。
    <button className="ui-btn ui-btn-sm ml-2" type="button" onClick={refresh}>刷新风险汇总</button>
  </div>
  if (!page) return <div className="p-2 text-muted">明细暂时不可用
    <button className="ui-btn ui-btn-sm ml-2" type="button" onClick={retry}>重试</button>
  </div>
  const cursor = page.next
  return <div className="mt-1 border-l border-hairline-soft pl-3">
    {!page.items.length && <p role="status" className="py-2 text-muted">风险或可见范围已变化，请重新核对。</p>}
    {!!page.items.length && page.items[0].count !== group.count &&
      <p role="status" className="py-2 text-muted">当前共有 {page.items[0].count} 项，汇总将在下次刷新时更新。</p>}
    <ul className="max-h-72 overflow-auto">
      {page.items.map(item => {
        const row = riskDetail(item)
        return <li key={item.target} className="border-b border-hairline-soft">
          <button type="button" className="w-full break-words py-2 text-left hover:underline" onClick={() => onOpen(project, row.ref)}>
            <span className="font-medium text-ink">{row.title}</span>
            <span className="block text-muted">{row.detail}</span>
          </button>
        </li>
      })}
    </ul>
    {(index > 0 || cursor) && <div className="flex flex-wrap items-center gap-2 py-1">
      {index > 0 && <button type="button" className="ui-btn ui-btn-sm" onClick={first}>回到首页</button>}
      {index > 0 && <button type="button" className="ui-btn ui-btn-sm" onClick={previous}>上一页</button>}
      <span className="text-muted">第 {index + 1} 页</span>
      {cursor && <button type="button" className="ui-btn ui-btn-sm" onClick={() => next(cursor)}>下一页</button>}
    </div>}
  </div>
}
