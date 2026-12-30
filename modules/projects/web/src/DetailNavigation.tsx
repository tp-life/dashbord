/** 详情在宽屏使用两级按钮，在窄屏使用系统分组选择器，两种布局都保留浏览器默认键盘和触屏行为。 */
import { useNarrowPanel } from './useNarrowPanel'
import { useRef } from 'react'
import { detailAreas, type DetailArea, type DetailTab } from './projectVisits'

/**
 * 接收 tabs（可见子项）、current（当前页签）、changes（改动数）及 onSelect（导航回调），返回两层导航。
 * 每个区域仅在当前项目挂载期间记忆上一次选择。权限或仓库变化后重新查找，绝不回放已失效的操作。
 */
export function DetailNavigation({ tabs, current, changes, onSelect }: {
  tabs: DetailTab[]
  current: DetailTab
  changes: number
  onSelect: (tab: DetailTab) => void
}) {
  const { ref, narrow } = useNarrowPanel(600)
  const last = useRef<Partial<Record<DetailArea, DetailTab>>>({})
  const areas = detailAreas(tabs)
  const active = areas.find(area => area.items.some(item => item.value === current))

  /** 接收 next（目标页签），无返回值。只在用户离开有效区域时记住位置，能力刷新本身不能改变选择。 */
  function select(next: DetailTab) {
    if (active) last.current[active.value] = current
    if (next !== current) onSelect(next)
  }

  return (
    <div ref={ref} className="min-w-0 space-y-2">
      {narrow ? (
        <label className="flex min-w-0 items-center gap-3 text-[13px]">
          <span className="shrink-0 text-muted">项目区域</span>
          <select className="ui-select h-11 min-w-0 flex-1" value={active ? current : ''}
            onChange={event => select(event.target.value as DetailTab)}>
            {!active && <option disabled value="">前往其他区域</option>}
            {areas.map(area => <optgroup key={area.value} label={area.label}>
              {area.items.map(item => <option key={item.value} value={item.value}>
                {item.label}{item.value === 'changes' && changes > 0 ? ' · ' + changes : ''}
              </option>)}
            </optgroup>)}
          </select>
        </label>
      ) : <>
        <nav aria-label="项目区域" className="flex flex-wrap gap-x-1 gap-y-1 border-b border-hairline pb-2">
          {areas.map(area => {
            const selected = area === active
            const previous = area.items.find(item => item.value === last.current[area.value])
            const target = selected ? current : (previous || area.items[0]).value
            return (
              <button type="button" key={area.value} aria-current={selected ? 'page' : undefined}
                onClick={() => select(target)}
                className={selected ? 'ui-btn ui-btn-primary' : 'ui-btn ui-btn-ghost'}>
                {area.label}
                {area.value === 'code' && tabs.includes('changes') && changes > 0 && <span className="text-[12px] tabular-nums" aria-label={changes + ' 项改动'}>{changes}</span>}
              </button>
            )
          })}
        </nav>
        {active && (active.items.length > 1 || active.items[0].value !== active.value) && (
          <nav aria-label={active.label + '子页面'} className="flex flex-wrap items-center gap-1">
            {active.items.map(item => (
              <button key={item.value} type="button" onClick={() => select(item.value)}
                aria-current={item.value === current ? 'page' : undefined}
                className={'ui-btn ui-btn-sm ' + (item.value === current ? 'font-semibold text-ink' : 'ui-btn-ghost text-muted')}>
                {item.label}
              </button>
            ))}
          </nav>
        )}
      </>}
    </div>
  )
}
