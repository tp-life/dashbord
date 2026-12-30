/** 专注路线只投影当前已采纳的计划，展开与预选状态仅保留在页面。任务顺序、会话和停点的同步及恢复仍由学习日负责。 */
import { useEffect, useRef, useState, type CSSProperties } from 'react'
import { usePanelSize } from './focusPanels'
import { acceptsStudyKey } from './studyKeys'
import type { Session, Task } from './study'

/** 在线和本机副本只提供任务快照与完成状态。离线或计划需要核对时不提供直接切换能力。 */
export type FocusPlan = {
  items: Task[]
  done: Record<string, boolean>
  move?: (task: Task, immersed: boolean, signal: AbortSignal) => Promise<void>
}

/** FocusRoute 接收任务列表及完成状态 plan、当前会话 session、切换锁 disabled、快捷键开关 shortcuts 和保存后切换回调 choose。
 * 返回顺序浏览与选择区。未找到当前任务时不推断其位置，已完成任务可见但不能再次开始。选择不会产生学习事件。
 */
export function FocusRoute({ plan, session, disabled, shortcuts, choose }: {
  plan: FocusPlan; session: Session; disabled: boolean; shortcuts: boolean; choose: (task: Task) => void
}) {
  const [expanded, expand] = useState(false)
  // 像素宽度仅在本机保留。以实际内容区宽度决定是否并排，避免宿主侧栏展开后挤压正文。
  const [width, resize] = usePanelSize('route', 232, 192, 304)
  const [selected, select] = useState('')
  const { items, done, move } = plan
  const index = items.findIndex(item => item.id === session.task.id)
  // 前后移动跳过已完成项，严格按已采纳顺序，不能在列表末尾绕回第一项。
  const previous = index > 0 ? items.slice(0, index).reverse().find(item => !done[item.id]) : undefined
  const next = items.slice(index + 1).find(item => !done[item.id])
  const target = items.find(item => item.id === selected && item.id !== session.task.id && !done[item.id])
  const cancel = useRef<HTMLButtonElement>(null)
  const heading = useRef<HTMLButtonElement>(null)
  /** dismiss 无参数，取消预选并把焦点交还路线入口，无返回值。移除按钮前先恢复焦点，允许连续键盘浏览。 */
  function dismiss() {
    heading.current?.focus({ preventScroll: true })
    select('')
  }
  useEffect(() => {
    if (!shortcuts || !move || disabled || index < 0) return
    /** navigate 接收原生键盘事件 e，仅在专注区预选未完成任务或取消预选，无返回值。
     * 保留编辑、输入法和弹层的键盘处理。先于窗口级退出逻辑消费取消键，方向键本身不保存、不开启新会话。
     */
    function navigate(e: KeyboardEvent) {
      if (!(e.target instanceof HTMLElement) || !e.target.closest('[aria-label="专注学习"]') || !acceptsStudyKey(e)) return
      if (target && e.key === 'Escape') {
        e.preventDefault()
        dismiss()
        return
      }
      const item = e.key === 'ArrowLeft' ? previous : e.key === 'ArrowRight' ? next : undefined
      if (!item) return
      e.preventDefault()
      select(item.id)
      // 防止接着按回车就确认切换。焦点进入安全的取消按钮，同时让窄屏用户看见当前预选。
      requestAnimationFrame(() => cancel.current?.focus())
    }
    document.addEventListener('keydown', navigate)
    return () => document.removeEventListener('keydown', navigate)
  }, [shortcuts, move, disabled, index, previous, next, target])
  if (index < 0 || items.length < 2) return null
  return <nav aria-label="专注任务路线" style={{ '--route-width': width + 'px' } as CSSProperties}
    className={'relative w-full min-w-0 space-y-2 text-sm ' + (expanded ? '@min-[64rem]/desk:w-[var(--route-width)] @min-[64rem]/desk:border-r @min-[64rem]/desk:border-hairline @min-[64rem]/desk:pr-3' : '')}>
    <div className="flex flex-wrap items-center gap-2">
      <button className="ui-btn ui-btn-sm" ref={heading} aria-expanded={expanded} onClick={() => expand(!expanded)}>
        {expanded ? '收起路线' : '任务路线'} · {index + 1}/{items.length}
      </button>
      {move && <>
        <button className="ui-btn ui-btn-sm" aria-keyshortcuts="ArrowLeft" disabled={disabled || !previous} onClick={() => select(previous!.id)}>上一步</button>
        <button className="ui-btn ui-btn-sm" aria-keyshortcuts="ArrowRight" disabled={disabled || !next} onClick={() => select(next!.id)}>下一步</button>
      </>}
    </div>
    {expanded && <div className="hidden flex-wrap items-center gap-2 text-xs text-muted @min-[64rem]/desk:flex">
      {/* 滑块负责键盘与辅助技术，分隔线允许直接拖动。捕获指针使快速拖出边缘时仍能连续调整。 */}
      <div aria-hidden="true" title="拖动调整路线宽度，双击恢复"
        className="absolute inset-y-0 -right-1.5 w-3 touch-none cursor-col-resize hover:bg-primary/10"
        onPointerDown={e => { if (e.button === 0) e.currentTarget.setPointerCapture(e.pointerId) }}
        onPointerMove={e => {
          if (!e.currentTarget.hasPointerCapture(e.pointerId)) return
          const nav = e.currentTarget.closest('nav')
          if (nav) resize(e.clientX - nav.getBoundingClientRect().left)
        }} onDoubleClick={() => resize(232)} />
      <label className="flex items-center gap-1">路线宽度
        <input type="range" min={192} max={304} value={width} aria-label="路线面板宽度" className="w-20"
          onChange={e => resize(Number(e.target.value))} />
      </label>
      <button className="underline" onClick={() => resize(232)}>恢复路线宽度</button>
    </div>}
    {expanded && <ol className="max-h-60 space-y-1 overflow-auto overscroll-contain @min-[64rem]/desk:max-h-[55dvh]">
      {items.map((item, i) => <li key={item.id}>
        <button className={'w-full rounded-lg p-2 text-left ' + (i === index ? 'bg-primary/10 text-primary' : 'hover:bg-surface-subtle')}
          aria-current={i === index ? 'step' : undefined} disabled={disabled || !move || i === index || done[item.id]} onClick={() => select(item.id)}>
          <span className="break-words">{i + 1}. {item.title}</span>
          <span className="ml-2 text-xs text-muted">{i === index ? '当前任务' : done[item.id] ? '已完成' : item.minutes + ' 分钟'}</span>
        </button>
      </li>)}
    </ol>}
    {expanded && !move && <p className="text-xs text-muted">当前只显示已保存的路线。切换任务请先保存退出，在今日页核对计划。</p>}
    {move && target && <div className="space-y-2 rounded-lg border border-hairline p-3">
      <p role="status" className="break-words">切换到「{target.title}」 · 计划 {target.minutes} 分钟</p>
      <p className="text-xs text-muted">保留当前任务和停点，不标记完成。目标任务有停点时继续原会话，否则开始新会话。切换后清除当前导师草稿。</p>
      <div className="flex flex-wrap gap-2">
        <button className="ui-btn ui-btn-sm" ref={cancel} disabled={disabled} onClick={dismiss}>取消切换</button>
        <button className="ui-btn ui-btn-sm ui-btn-primary" disabled={disabled} onClick={() => choose(target)}>保存停点并切换</button>
      </div>
    </div>}
  </nav>
}
