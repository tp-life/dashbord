/** 提交记录的定高窗口。只保留视口附近和正在接受键盘操作的行，详情选择与 DOM 生命周期相互独立。 */
import { useLayoutEffect, useRef, useState, type KeyboardEvent } from 'react'
import { Tag as TagIcon } from 'lucide-react'
import { relTime, type CommitCI } from './api'
import { StateIcon } from './CITab'
import { COMMIT_PAGE, GRAPH_COLORS, type CommitFeed, type GraphRow } from './graph'

const ROW_H = 34
const LANE_W = 12
const BUFFER = 8

/** 接收 feed（已加载摘要及布局）、ci（平台状态）、selected（详情提交号）和 select（选择回调）。
 * 返回只挂载可见区的提交列表，无网络请求。没有尺寸观测器时由滚动及窗口大小变化更新范围。
 */
export function CommitWindow({ feed, ci, selected, select }: {
  feed: CommitFeed
  ci: Record<string, CommitCI>
  selected: string | null
  select: (sha: string) => void
}) {
  const root = useRef<HTMLDivElement>(null)
  const pending = useRef<number | null>(null)
  const [active, setActive] = useState(0)
  const [range, setRange] = useState({ start: 0, end: 32 })
  const width = feed.lanes * LANE_W + 8

  /** 无参数，返回解除滚动、缩放和尺寸观察的函数。视口定位仅以行高计算，无需遍历已加载的历史。 */
  useLayoutEffect(() => {
    const node = root.current
    if (!node) return
    /** 无参数无返回值。只有跨越行界或尺寸变化才改变显示范围，列表小于窗口时由渲染端截断。 */
    function measure() {
      if (!node) return
      const start = Math.max(0, Math.floor(node.scrollTop / ROW_H) - BUFFER)
      const end = Math.ceil((node.scrollTop + node.clientHeight) / ROW_H) + BUFFER
      setRange(old => old.start === start && old.end === end ? old : { start, end })
    }
    measure()
    const observer = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(measure) : undefined
    observer?.observe(node)
    node.addEventListener('scroll', measure, { passive: true })
    window.addEventListener('resize', measure)
    return () => {
      node.removeEventListener('scroll', measure)
      window.removeEventListener('resize', measure)
      observer?.disconnect()
    }
  }, [feed.count])

  /** 无参无返回值。先挂载新目标再聚焦，避免跳到末尾时焦点落回页面顶部。 */
  useLayoutEffect(() => {
    if (pending.current !== active) return
    pending.current = null
    root.current?.querySelector<HTMLButtonElement>(`[data-commit-index="${active}"]`)?.focus({ preventScroll: true })
  }, [active])

  /** 接收 event（键盘事件）及 index（当前行序号），无返回值。方向键移动焦点，确认键由原生按钮打开详情。 */
  function move(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    const node = root.current
    if (!node || event.altKey || event.ctrlKey || event.metaKey) return
    const step = Math.max(1, Math.floor(node.clientHeight / ROW_H) - 1)
    const targets: Record<string, number> = {
      ArrowDown: index + 1, ArrowUp: index - 1, PageDown: index + step, PageUp: index - step, Home: 0, End: feed.count - 1,
    }
    if (!Object.hasOwn(targets, event.key)) return
    event.preventDefault()
    const next = Math.min(feed.count - 1, Math.max(0, targets[event.key]))
    if (next === index) return
    const top = next * ROW_H
    if (top < node.scrollTop) node.scrollTop = top
    else if (top + ROW_H > node.scrollTop + node.clientHeight) node.scrollTop = top + ROW_H - node.clientHeight
    pending.current = next
    setActive(next)
  }

  const visible: number[] = []
  for (let i = range.start; i < Math.min(range.end, feed.count); i++) visible.push(i)
  // 手动滚动时保留当前键盘入口，确保滚回视口或再次按 Tab 时已有可聚焦的行。
  if (active < range.start) visible.unshift(active)
  else if (active >= range.end) visible.push(active)
  return <div ref={root} className="max-h-[70vh] overflow-auto" role="list" aria-label="已载入的提交">
    <div role="presentation" className="relative" style={{ height: feed.count * ROW_H }}>
      {visible.map(index => {
        const page = feed.pages[Math.floor(index / COMMIT_PAGE)]
        const offset = index % COMMIT_PAGE
        const c = page.items[offset]
        const check = ci[c.sha]
        return <div key={c.sha} role="listitem" aria-posinset={index + 1} aria-setsize={feed.count}
          className={`absolute inset-x-0 flex items-center gap-2 pr-3 ${selected === c.sha ? 'bg-surface-sunken' : 'hover:bg-surface'}`}
          style={{ top: index * ROW_H, height: ROW_H }}>
          <button type="button" className="flex h-full min-w-0 flex-1 items-center gap-2 text-left focus-visible:outline-offset-[-2px]"
            aria-pressed={selected === c.sha} title={c.subject} data-commit-index={index} tabIndex={active === index ? 0 : -1}
            onFocus={() => setActive(index)} onKeyDown={event => move(event, index)} onClick={() => select(c.sha)}>
            {feed.simple ? <span className="pl-2 font-mono text-xs text-muted">{c.sha.slice(0, 7)}</span> :
              <GraphCell row={page.graph[offset]} width={width} />}
            <span className="min-w-0 flex-1 truncate text-[13px] text-ink">
              {c.refs?.map(ref => <RefChip key={ref} name={ref} />)}
              {c.subject}
            </span>
            <span className="hidden w-24 shrink-0 truncate text-[12px] text-muted sm:block">{c.author}</span>
            <span className="w-20 shrink-0 text-right text-[12px] text-muted">{relTime(c.at)}</span>
          </button>
          {check ? <a href={check.url} target="_blank" rel="noopener noreferrer" tabIndex={active === index ? 0 : -1}
            onFocus={() => setActive(index)} aria-label={`GitHub Actions，${check.runs} 次运行`}>
            <StateIcon state={check.state} className="h-3.5 w-3.5" />
          </a> : <span className="w-3.5 shrink-0" />}
        </div>
      })}
    </div>
  </div>
}

/** 接收 name（引用显示名），返回分支或标签标记，不解析为可执行参数。 */
function RefChip({ name }: { name: string }) {
  const head = name.startsWith('HEAD -> ')
  const label = head ? name.slice(8) : name.replace(/^tag: /, '')
  const tag = name.startsWith('tag: ')
  const remote = !head && !tag && label.includes('/')
  return (
    <span
      className={`mr-1.5 inline-flex items-center gap-0.5 rounded px-1 align-[1px] font-mono text-[10.5px] leading-4 ${
        head ? 'bg-tone-info text-white' : tag ? 'bg-tone-warn-soft text-tone-warn' : remote ? 'bg-surface-sunken text-muted' : 'bg-tone-info-soft text-tone-info'
      }`}
    >
      {tag && <TagIcon className="h-2.5 w-2.5" />}
      {label}
    </span>
  )
}

/** 接收 row（单行轨道）和 width（列表统一像素宽度），返回当前行的连线和节点，无异常。 */
function GraphCell({ row, width }: { row: GraphRow; width: number }) {
  /** 接收 l（轨道号），返回节点横坐标，单位为像素。 */
  const x = (l: number) => 8 + l * LANE_W
  const mid = ROW_H / 2
  /** 接收 l（轨道号），返回其固定色值，跨页保持一致。 */
  const col = (l: number) => GRAPH_COLORS[l % GRAPH_COLORS.length]
  const sha = row.above[row.lane]
  return (
    <svg aria-hidden width={width} height={ROW_H} className="shrink-0">
      {row.above.map((s, i) => {
        if (!s) return null
        if (i === row.lane) return row.fresh ? null : <line key={'a' + i} x1={x(i)} y1={0} x2={x(i)} y2={mid} stroke={col(i)} strokeWidth={2} />
        if (s === sha) return <path key={'m' + i} d={`M${x(i)} 0 C${x(i)} ${mid / 2},${x(row.lane)} ${mid / 2},${x(row.lane)} ${mid}`} fill="none" stroke={col(i)} strokeWidth={2} />
        return <line key={'p' + i} x1={x(i)} y1={0} x2={x(i)} y2={ROW_H} stroke={col(i)} strokeWidth={2} />
      })}
      {row.parentLanes.map((pl, k) =>
        pl === row.lane ? (
          <line key={'d' + k} x1={x(pl)} y1={mid} x2={x(pl)} y2={ROW_H} stroke={col(pl)} strokeWidth={2} />
        ) : (
          <path key={'d' + k} d={`M${x(row.lane)} ${mid} C${x(row.lane)} ${mid + mid / 2},${x(pl)} ${mid + mid / 2},${x(pl)} ${ROW_H}`} fill="none" stroke={col(pl)} strokeWidth={2} />
        ),
      )}
      <circle cx={x(row.lane)} cy={mid} r={4} fill="var(--color-canvas, #fff)" stroke={col(row.lane)} strokeWidth={2} />
    </svg>
  )
}
