/** 桌面侧栏与移动抽屉共用项目查找及分区折叠。通过宿主原有导航切换页面，单纯搜索或折叠不改变最近访问。 */
import { useMemo, useState } from 'react'
import { Archive, ChevronRight, FolderGit2, Pin } from 'lucide-react'
import { SidebarNav, type NavItem } from './runtime'
import type { ProjectSummary } from './api'
import { sidebarMatches } from './sidebarSearch'

/** 接收 items（按展示顺序排列的导航），返回连续分区。仅合并相邻同名区，保留插槽声明的位置和顺序，无异常。 */
function sectionsOf(items: NavItem[]) {
  const groups: { name: string; items: NavItem[] }[] = []
  for (const item of items) {
    const name = item.section || ''
    if (groups.at(-1)?.name !== name) groups.push({ name, items: [] })
    groups[groups.length - 1].items.push({ ...item, section: undefined })
  }
  return groups
}

/** 接收 items（已授权导航）、projects（完整项目目录）、active（当前页）与 onSelect（显式导航），返回侧栏。
 * 加载中不使用残页参与查找。按项目名或标签查找时保留分区折叠状态，清空搜索后恢复原位置，无网络错误。 */
export function ProjectSidebar({ items, projects, active, onSelect }: {
  items: NavItem[]
  projects: ProjectSummary[] | null
  active: string
  onSelect: (id: string) => void
}) {
  const [query, setQuery] = useState('')
  const [limit, setLimit] = useState(20)
  const [closed, setClosed] = useState<Set<string>>(() => new Set())
  const sections = useMemo(() => sectionsOf(items), [items])
  const matches = useMemo(() => sidebarMatches(projects ?? [], query), [projects, query])
  /** 接收 text（输入框内容），无返回值。新查询重新限制初次渲染数量，避免已展开的上次查询挂载大量结果。 */
  function edit(text: string) {
    setLimit(20)
    setQuery(text)
  }
  /** 接收 id（实际选中的项目或页面），无返回值。只在导航时清除搜索词，不自动选择第一个同名项目。 */
  function pick(id: string) {
    edit('')
    onSelect(id)
  }
  /** 接收 name（分区名），无返回值。仅在当前工作区组件内折叠，不修改原项目的置顶或分组。 */
  function toggle(name: string) {
    const next = new Set(closed)
    if (next.has(name)) next.delete(name)
    else next.add(name)
    setClosed(next)
  }

  return <>
    <div className="mb-2 px-1">
      <input type="search" aria-label="快速查找项目" placeholder="项目名、短名或标签" className="ui-input w-full min-w-0 text-[13px]"
        value={query} onChange={event => edit(event.target.value)}
        onKeyDown={event => {
          if (event.nativeEvent.isComposing) return
          if (event.key === 'Escape' && query) {
            event.preventDefault()
            event.stopPropagation()
            edit('')
          } else if (event.key === 'Enter' && matches.length === 1) {
            event.preventDefault()
            pick(matches[0].id)
          }
        }} />
    </div>
    {query.trim() ? <>
      <p role="status" className="px-2 py-1 text-[12px] text-muted">{!projects ? '项目目录尚未就绪' : `找到 ${matches.length} 个项目`}</p>
      <SidebarNav active={active} onSelect={pick} items={matches.slice(0, limit).map(p => ({
        id: p.id, label: p.name + ' · ' + p.slug, icon: p.archived ? Archive : p.pinned ? Pin : FolderGit2,
        badge: p.archived ? '已归档' : undefined,
      }))} />
      {matches.length > limit && <button type="button" className="ui-btn ui-btn-sm" onClick={event => {
        event.stopPropagation()
        setLimit(limit + 30)
      }}>显示更多项目</button>}
    </> : sections.map(({ name, items: rows }, index) => (
      <div key={name + ':' + index}>
        {name && <button type="button" aria-expanded={!closed.has(name)}
          className="mt-2 flex min-h-8 w-full items-center gap-1 px-2 text-[12px] text-muted hover:text-ink"
          onClick={event => { event.stopPropagation(); toggle(name) }}>
          <ChevronRight className={`h-3 w-3 ${closed.has(name) ? '' : 'rotate-90'}`} />
          <span className="truncate">{name}</span><span className="ml-auto">{rows.length}</span>
        </button>}
        {!closed.has(name) && <SidebarNav items={rows} active={active} onSelect={pick} />}
      </div>
    ))}
  </>
}
