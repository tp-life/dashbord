/** 决策草稿复用当前项目时间线，跨页只保留人工选择，关闭模板后清空本机候选。 */
import { useEffect, useState } from 'react'
import { api } from './runtime'
import { checkedActivityPage } from './activityTimeline'

/** 任务的标题供当前视图辨认。创建时只提交标识与读取版本，避免将标题复制到笔记。 */
export type DecisionPick = { id: string; title: string; at: string }
type Page = { items: DecisionPick[]; next?: string }
type Props = { project: string; selected: DecisionPick[]; busy: boolean; onChange: (rows: DecisionPick[]) => void }

/** 接收项目标识、已选任务、提交状态和选择回调，返回分页选择器。查询失败允许保留选择并重试。 */
export function DecisionTaskPicker({ project, selected, busy, onChange }: Props) {
  const [query, setQuery] = useState('')
  const [history, setHistory] = useState([''])
  const [page, setPage] = useState<Page | null>()
  useEffect(() => {
    const controller = new AbortController()
    // 输入切换或关闭时取消旧分页，避免同一个位置误选上一批标题。只查询单项目任务，不扩大到项目组。
    const timer = window.setTimeout(() => {
      void api<Page>('/api/projects-hub/' + encodeURIComponent(project) + '/activity/query', {
        method: 'POST', signal: controller.signal, cache: 'no-store',
        body: JSON.stringify({ scope: 'project', source: 'task', query, cursor: history[history.length - 1] }),
      }).then(result => {
        if (!controller.signal.aborted) setPage(checkedActivityPage(result, 'task', project, 'project', history[history.length - 1]))
      }).catch(() => { if (!controller.signal.aborted) setPage(null) })
    }, 220)
    return () => { window.clearTimeout(timer); controller.abort() }
  }, [project, query, history])

  /** 接收分页游标栈，清理当前页面并开始新请求。没有返回值，失败在列表中提示。 */
  function changePage(cursors: string[]) {
    setPage(undefined)
    setHistory(cursors)
  }

  return <fieldset className="w-full space-y-2" disabled={busy}>
    <legend className="mb-1">关联本项目任务 · 已选 {selected.length}/12（可选）</legend>
    {selected.map(item => <button type="button" key={item.id} className="ui-btn ui-btn-sm mr-1 max-w-full"
      onClick={() => onChange(selected.filter(row => row.id !== item.id))}>
      <span className="truncate">{item.title} · {item.id.slice(0, 8)}</span> ×
    </button>)}
    <input className="ui-input w-full" value={query} aria-label="搜索决策关联任务" placeholder="搜索任务或输入 #编号"
      onChange={event => { setQuery(event.target.value); changePage(['']) }} />
    <div className="max-h-40 overflow-auto">
      {page === undefined && <p>正在查询任务…</p>}
      {page === null && <button type="button" onClick={() => changePage([...history])}>任务暂不可用 · 重试</button>}
      {page && !page.items?.length && <p>没有匹配的任务</p>}
      {page?.items?.map(item => <label className="flex items-center gap-2 py-1" key={item.id}>
        <input type="checkbox" checked={selected.some(row => row.id === item.id)}
          disabled={!item.at || (selected.length >= 12 && !selected.some(row => row.id === item.id))}
          onChange={event => onChange(event.target.checked ? [...selected, item] : selected.filter(row => row.id !== item.id))} />
        <span className="truncate">{item.title}</span><span className="text-muted">{item.id.slice(0, 8)}</span>
      </label>)}
    </div>
    <div className="flex justify-end gap-3">
      {history.length > 1 && <button type="button" onClick={() => changePage(history.slice(0, -1))}>上一页</button>}
      {page?.next && <button type="button" onClick={() => changePage([...history, page.next!])}>下一页</button>}
    </div>
  </fieldset>
}
