/** 报告计划来源只在当前预览中可见。筛选、页码和导航引用属于本机临时状态，不写入报告或同步配置。 */
import { useMemo, useState } from 'react'
import { openLink } from './runtime'

/** 单条对照所用的可见来源。同一任务可有不同的计划目标，也可能先后出现在多次结转决定中。 */
export type PlanSource = { group: string; ref: string; label: string }

const pageSize = 12

/** 接收 project（项目标识）和 rows（已授权的报告来源数组），返回筛选及分页导航，无网络请求。
 * 只接受项目支持的任务和里程碑定位。点击后由目标页面重新解析当前权限，来源失效不回退到标题搜索。
 */
export function ReportPlanSources({ project, rows }: { project: string; rows: PlanSource[] }) {
  const [group, setGroup] = useState('')
  const [query, setQuery] = useState('')
  const [page, setPage] = useState(0)
  const groups = useMemo(() => Array.from(new Set(rows.map(item => item.group))), [rows])
  const visible = useMemo(() => {
    const keyword = query.trim().toLowerCase()
    return rows.filter(item => (!group || item.group === group) && (!keyword || item.label.toLowerCase().includes(keyword)))
  }, [group, query, rows])
  const first = page * pageSize
  const current = visible.slice(first, first + pageSize)

  /** 接收 ref（服务端生成的稳定标识），无返回值。未知或不完整的定位串不能作为宿主导航参数。 */
  function inspect(ref: string) {
    if (/^(task|milestone):[A-Za-z0-9_.-]{1,128}$/.test(ref)) openLink({ module: 'projects', tab: project, ref })
  }

  return <details className="space-y-2 rounded-md border border-hairline-soft p-3">
    <summary className="cursor-pointer font-medium">核对计划与交付来源 · {rows.length} 条</summary>
    <p className="text-muted">筛选只影响下方来源列表。打开任务或里程碑可核对当前状态。</p>
    <div className="flex flex-wrap gap-2">
      <select className="ui-select max-w-full" value={group} aria-label="筛选报告栏目"
        onChange={event => { setGroup(event.target.value); setPage(0) }}>
        <option value="">全部栏目</option>
        {groups.map(name => <option key={name} value={name}>{name}</option>)}
      </select>
      <input className="ui-input min-w-0 flex-1" type="search" value={query} aria-label="搜索报告来源"
        placeholder="搜索编号、标题或结果" onChange={event => { setQuery(event.target.value); setPage(0) }} />
    </div>
    <ul className="divide-y divide-hairline-soft">
      {current.map((item, index) => <li key={first + index}>
        <button type="button" className="w-full break-words py-2 text-left hover:underline" onClick={() => inspect(item.ref)}>
          <span className="mr-2 text-muted">{item.group}</span>{item.label}
        </button>
      </li>)}
    </ul>
    <div className="flex flex-wrap items-center gap-2">
      <span role="status" className="mr-auto text-muted">{visible.length
        ? '第 ' + (first + 1) + '–' + (first + current.length) + ' 条，共 ' + visible.length + ' 条'
        : '没有匹配的来源'}</span>
      {visible.length > pageSize && <>
        <button type="button" className="ui-btn ui-btn-sm" disabled={!page} onClick={() => setPage(page - 1)}>上一页</button>
        <button type="button" className="ui-btn ui-btn-sm" disabled={first + pageSize >= visible.length} onClick={() => setPage(page + 1)}>下一页</button>
      </>}
    </div>
  </details>
}
