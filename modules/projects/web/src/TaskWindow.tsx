/** 看板和甘特图只挂载视口附近的任务。分段高度、焦点和拖动保留范围是本机视图状态，不写入同步或备份。 */
import { useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import type { Task } from './api'
import type { BoardColumn } from './boardColumns'
import { restorePosition } from './restorePosition'
import { taskKey } from './taskSessions'

const size = 24
type FocusTarget = { key: string; top?: number }

/** 接收 layout（列顺序）、columns（显示中的列数组映射）和 saving（布尔值，移动是否尚未核对），
 * 返回容器引用、待定位的复合键和菜单移动后的定位登记函数。
 * 快捷键和抽屉返回都从完整筛选结果挑选目标。目标已被移除或出现模态窗口时放弃本次定位，无异常。 */
export function useBoardFocus(layout: BoardColumn[], columns: Record<string, Task[]>, saving: boolean) {
  const root = useRef<HTMLDivElement>(null)
  const [target, setTarget] = useState<FocusTarget>()
  const [moveKey, followMove] = useState('')

  /** 无参数，返回可选的监听清理函数。菜单提交后以重读结果为准，失败回退时也只找原卡片。
   * 保存期间用户可能已用键盘或指针离开。此时取消本次定位，防止慢回执突然滚动页面。 */
  useLayoutEffect(() => {
    if (!moveKey) return
    if (!saving) {
      followMove('')
      const board = root.current
      const active = document.activeElement
      if (!board?.getClientRects().length || document.hidden) return
      // 若宿主已经把焦点还给原卡片的按钮，可继续定位。其他控件获得的焦点不得覆盖。
      if (active && active !== document.body &&
          active.closest('[data-board-index]')?.querySelector<HTMLElement>('[data-task-return]')?.dataset.taskReturn !== moveKey) return
      setTarget({ key: moveKey })
      return
    }
    const controller = new AbortController()
    /** 无参数和返回值。只撤销本机焦点意图，不中断已发送的位置请求，重复执行安全。 */
    function cancel() {
      followMove('')
    }
    for (const event of ['pointerdown', 'keydown', 'wheel', 'blur']) {
      window.addEventListener(event, cancel, { signal: controller.signal, passive: true, capture: event !== 'blur' })
    }
    return () => controller.abort()
  }, [moveKey, saving])
  useLayoutEffect(() => {
    const board = root.current
    if (!board) return
    /** 接收 event（模块内的方向或任务键事件），无返回值。按列找邻居，避免每次键入都展开整板并编码所有任务。 */
    function locate(event: Event) {
      const { key, top, step } = (event as CustomEvent<{ key?: string; top?: number; step?: number }>).detail
      if (key) { setTarget({ key, top }); return }
      if (step !== 1 && step !== -1) return
      const active = document.activeElement?.closest<HTMLElement>('[data-board-index]')
      const inside = active && board?.contains(active)
      let column = inside ? layout.findIndex(item => item.id === active.dataset.boardColumn) : step > 0 ? 0 : layout.length - 1
      let index = inside ? Number(active.dataset.boardIndex) + step : undefined
      while (layout[column]) {
        const rows = columns[layout[column].id]
        const row = rows[index ?? (step > 0 ? 0 : rows.length - 1)]
        if (row) { setTarget({ key: taskKey(row) }); return }
        column += step
        index = undefined
      }
    }
    board.addEventListener('projects:board-focus', locate)
    return () => board.removeEventListener('projects:board-focus', locate)
  }, [layout, columns])

  useLayoutEffect(() => {
    if (!target) return
    setTarget(undefined)
    const board = root.current
    if (!board || document.querySelector('[aria-modal="true"]')) return
    // 此时目标段已经在同一轮提交中挂载。只枚举真实标题，复合键无需拼入选择器。
    for (const node of board.querySelectorAll<HTMLButtonElement>('button[data-task-return]')) {
      if (node.dataset.taskReturn !== target.key) continue
      if (target.top !== undefined) restorePosition(node, target.top)
      else node.focus({ preventScroll: true })
      node.scrollIntoView({ block: 'nearest', inline: 'nearest' })
      break
    }
  }, [target])
  return { root, focusKey: target?.key, followMove }
}

/** 接收 rows（单列快照）、pin（拖动或保存中的任务标识）、focusKey（待聚焦复合键）及 render（卡片渲染函数）。
 * 返回连续分段。固定两端与键盘所在段的前后邻段，保证双向 Tab 可从列外进入并越过边界。失效定位无需重试。 */
export function TaskWindows({ rows, pin, focusKey, render }: {
  rows: Task[]
  pin?: string
  focusKey?: string
  render: (task: Task, index: number) => ReactNode
}) {
  // 快捷键连续移动时复用本列索引，避免每次定位都为上万张卡片重新编码复合键。
  const positions = useMemo(() => new Map(rows.map((task, index) => [taskKey(task), index])), [rows])
  const target = focusKey ? positions.get(focusKey) ?? -1 : -1
  return <TaskSegments rows={rows} pin={pin} target={target} render={render} />
}

/** 接收 rows（包含稳定标识的有序任务数组）、pin（操作中的可选标识）、target（可选焦点下标）和 render（单项渲染函数）。
 * 返回按视口挂载的任务段。看板另有快捷键索引，甘特图只需要保留编辑或拖动中的行。找不到旧标识时无需重试。 */
export function TaskSegments<T extends { id: string }>({ rows, pin, target = -1, render }: {
  rows: readonly T[]
  pin?: string
  target?: number
  render: (row: T, index: number) => ReactNode
}) {
  const [focused, setFocused] = useState<number>()
  const pinned = useMemo(() => pin ? rows.findIndex(task => task.id === pin) : -1, [pin, rows])
  return <div onBlurCapture={event => {
    if (!event.currentTarget.contains(event.relatedTarget)) setFocused(undefined)
  }}>
    {Array.from({ length: Math.ceil(rows.length / size) }, (_, page) =>
      <TaskSegment key={page} count={Math.min(size, rows.length - page * size)}
        force={page === 0 || (page + 1) * size >= rows.length || page === Math.floor(pinned / size) || page === Math.floor(target / size) ||
          (focused !== undefined && Math.abs(page - focused) <= 1)}
        activate={() => setFocused(page)}>
        {() => rows.slice(page * size, (page + 1) * size).map((task, offset) => render(task, page * size + offset))}
      </TaskSegment>)}
  </div>
}

/** 接收 count（本段卡片数）、force（焦点或操作需要）、activate（聚焦通知）及 children（延迟渲染回调）。
 * 返回等高占位或卡片。无可见性接口时展示全部内容，无尺寸接口时在挂载时记录实际高度。 */
function TaskSegment({ count, force, activate, children }: {
  count: number
  force: boolean
  activate: () => void
  children: () => ReactNode
}) {
  const ref = useRef<HTMLDivElement>(null)
  const measured = useRef<{ count: number; height: number } | undefined>(undefined)
  const [near, setNear] = useState(typeof IntersectionObserver === 'undefined')
  const shown = near || force
  useLayoutEffect(() => {
    const node = ref.current
    if (!node || typeof IntersectionObserver === 'undefined') return
    // 甘特图在面板内独立滚动。以窗口为根时，面板会先裁掉屏幕外的行，
    // 导致预加载距离无法生效。直接从已挂载的节点定位滚动容器，看板仍使用窗口。
    const root = node.closest('[data-task-scroll]')
    const observer = new IntersectionObserver(entries => {
      setNear(entries[entries.length - 1].isIntersecting)
    }, { root, rootMargin: '800px 0px' })
    observer.observe(node)
    return () => observer.disconnect()
  }, [])
  useLayoutEffect(() => {
    const node = ref.current
    if (!node || !shown) return
    /** 无参数和返回值。折叠页的零高度不能覆盖上次测量，否则整列会在切回时同时挂载。 */
    function measure() {
      const height = node?.offsetHeight
      if (height) measured.current = { count, height }
    }
    measure()
    const observer = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(measure)
    observer?.observe(node)
    return () => observer?.disconnect()
  }, [shown, count])
  const height = measured.current?.count === count ? measured.current.height : count * 100
  return <div ref={ref} onFocusCapture={activate} data-board-placeholder={shown ? undefined : ''}
    style={shown ? undefined : { height }} className="flow-root">
    {shown && children()}
  </div>
}
