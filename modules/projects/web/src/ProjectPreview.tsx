/** 首批入口只负责打开项目，不基于局部结果进行搜索、全选或提交。 */
import { useState } from 'react'
import type { ProjectSummary } from './api'
import { ProjectAvatar } from './visual'

/** 接收 items（未归档摘要）、complete（完整目录或空值）、recent（本机最近访问标识）和 open（导航回调），返回最多六个已加载的入口。
 * 排序只作用于当前页副本。空页不暗示工作台为空，最终结果由完整目录展示。 */
export function ProjectPreview({ items, complete, recent, open }: {
  items: ProjectSummary[]
  complete: ProjectSummary[] | null
  recent: string[]
  open: (id: string) => void
}) {
  // 目录收齐的瞬间可能正有键盘或触控焦点。只为已聚焦的按钮保留位置，沿用新目录确认过的名称与可见性。
  const [focused, setFocused] = useState('')
  const retained = complete && focused ? complete.find(item => item.id === focused && !item.archived) : undefined
  if (!retained && (!items.length || complete)) return null
  const ranks = new Map(recent.map((id, index) => [id, index]))
  const shown = retained ? [retained] : [...items].sort((a, b) =>
    (ranks.get(a.id) ?? recent.length) - (ranks.get(b.id) ?? recent.length) ||
    Number(!!b.pinned) - Number(!!a.pinned) || a.name.localeCompare(b.name)).slice(0, 6)
  return (
    <section className="mb-3 space-y-2" aria-label="先打开已加载的项目">
      <p role="status" className="text-[13px] text-muted">
        {retained ? '项目已全部加载，按 Tab 可继续浏览。' : '正在读取其余项目，可先打开已加载的项目。'}
      </p>
      <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
        {shown.map(item => (
          <button type="button" key={item.id} data-project-row={item.id}
            onFocus={() => setFocused(item.id)} onBlur={() => setFocused('')} onClick={() => open(item.id)}
            className="ui-card ui-card-link flex min-w-0 items-center gap-2 p-3 text-left">
            <ProjectAvatar project={item} size={28} />
            <span className="min-w-0">
              <span className="block truncate text-sm font-medium">{item.name}</span>
              <span className="block truncate text-xs text-muted">{item.slug}</span>
            </span>
          </button>
        ))}
      </div>
    </section>
  )
}
