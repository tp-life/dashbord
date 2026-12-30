/** 专注手写批注。临时路径只在本组件内显示，抬笔后由上层用普通停点操作号保存。 */
import { useRef, useState, type PointerEvent } from 'react'
import type { InkStroke } from './study'

/** stroke 接收归一化坐标数组与稳定标识，返回不可执行的图元。单击只产生一个点，无异常。 */
function stroke(xy: number[], id: string) {
  return xy.length === 2 ? <circle key={id} cx={xy[0]} cy={xy[1]} r={2} fill="currentColor" /> :
    <polyline key={id} points={xy.join(' ')} fill="none" stroke="currentColor" strokeWidth={4} strokeLinejoin="round" strokeLinecap="round" />
}

/** FocusInk 接收笔划、可选的落笔和撤销回调与禁用标记，返回等比例画布。没有写权限时只读，保存失败由停点队列反馈。 */
export function FocusInk({ ink, save, disabled }: {
  ink: InkStroke[]; save?: (change: { ink?: number[]; erase?: string }) => void; disabled?: boolean
}) {
  const pointer = useRef<number | null>(null)
  const points = useRef<number[]>([])
  const [, draw] = useState(0)

  /** move 接收已捕获的指针事件，追加坐标，无返回值。排除误触及重复点，长笔划按比例降采样保留起点和末端。 */
  function move(e: PointerEvent<SVGSVGElement>) {
    if (pointer.current !== e.pointerId) return
    const box = e.currentTarget.getBoundingClientRect()
    if (!box.width || !box.height) return
    const x = Math.round(Math.min(1, Math.max(0, (e.clientX - box.left) / box.width)) * 1000)
    const y = Math.round(Math.min(1, Math.max(0, (e.clientY - box.top) / box.height)) * 500)
    let xy = points.current
    if (xy.at(-2) === x && xy.at(-1) === y) return
    if (xy.length >= 2048) xy = points.current = xy.filter((_, i) => i % 4 < 2)
    xy.push(x, y)
    draw(v => v + 1)
  }

  /** finish 接收指针事件和是否确认落笔，返回空。系统取消、脱离捕获时丢弃临时路径，不生成残缺记录。 */
  function finish(e: PointerEvent<SVGSVGElement>, commit: boolean) {
    if (pointer.current !== e.pointerId) return
    if (commit) move(e)
    const ink = points.current
    pointer.current = null
    points.current = []
    draw(v => v + 1)
    if (commit && ink.length) save?.({ ink })
  }

  return <details className="my-2 rounded-lg border border-hairline p-2">
    <summary className="cursor-pointer">手写批注 · {ink.length} 笔</summary>
    {save && <p className="mb-2 mt-1 text-xs text-muted">用笔、手指或鼠标书写，抬笔后随停点保存。仅同步笔迹，不会传给导师。</p>}
    <svg viewBox="0 0 1000 500" preserveAspectRatio="none" className={'aspect-[2/1] w-full rounded bg-surface-2 text-ink ' + (save ? 'touch-none cursor-crosshair' : '')}
      aria-label="手写批注画布" role="img"
      onPointerDown={e => {
        if (!save || disabled || e.button !== 0 || pointer.current !== null) return
        e.currentTarget.setPointerCapture(e.pointerId)
        pointer.current = e.pointerId
        move(e)
      }} onPointerMove={move} onPointerUp={e => finish(e, true)}
      onPointerCancel={e => finish(e, false)} onLostPointerCapture={e => finish(e, false)}>
      {ink.map(v => stroke(v.xy, v.id))}
      {!!points.current.length && stroke(points.current, 'preview')}
    </svg>
    {save && <button className="ui-btn ui-btn-sm" disabled={disabled || !ink.length} onClick={() => save({ erase: ink.at(-1)!.id })}>撤销上一笔</button>}
  </details>
}
