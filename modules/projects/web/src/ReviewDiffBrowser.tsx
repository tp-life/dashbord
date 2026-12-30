/** PR 与 MR 共用按文件阅读的统一差异。只挂载当前分段，导航和写评论的目标相互独立。 */
import { useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { ReviewAnchor, ReviewDiff, ReviewLine } from './api'
import { adjacentReviewPoint, reviewNavigation, reviewWindow, sameReviewLine, type ReviewPosition } from './reviewNavigation'
import { useNarrowPanel } from './useNarrowPanel'

type Props = {
  diff: ReviewDiff
  page: number
  previous?: ReviewAnchor
  selected?: ReviewAnchor
  disabled: boolean
  select: (anchor?: ReviewAnchor) => void
  verified: (anchor?: ReviewAnchor) => void
}

/** 接收 row（服务端显示行）和 narrow（是否为窄窗），返回保留新旧侧身份的行号。行号缺失时只显示已有值，无异常。 */
function Coordinates({ row, narrow }: { row: ReviewLine; narrow: boolean }) {
  if (narrow) return <span className="w-14 shrink-0 break-all text-right text-muted">
    {row.kind === '-' ? '旧' + row.old : row.kind === '+' ? '新' + row.new : row.new}
  </span>
  return <>
    <span className="w-12 shrink-0 break-all text-right text-muted">{row.old}</span>
    <span className="w-12 shrink-0 break-all text-right text-muted">{row.new}</span>
  </>
}

/** 接收 diff（单页差异）、page（远端页号）、previous（旧位置）、selected（已选位置）和 disabled（提交锁）。
 * select 仅在人工点选时变更评论位置，verified 向父窗口报告本页精确匹配的已选行。失效时只标出候选，禁止代选。
 * 返回文件及分段阅读器。切换远端页或加载失败时由调用者卸载，清除位置及复核结果。
 */
export function ReviewDiffBrowser({ diff, page, previous, selected, disabled, select, verified }: Props) {
  const { ref, narrow } = useNarrowPanel(540)
  const viewport = useRef<HTMLDivElement>(null)
  const index = useMemo(() => reviewNavigation(diff, page, previous), [diff, page, previous])
  const exact = selected && index.points.find(point => sameReviewLine(point.anchor, selected))
  const [position, setPosition] = useState<ReviewPosition>(() => {
    // 回到修改页时定位仍然有效的原行。旧位置失效时只优先展示所在文件，候选不会成为评论目标。
    if (exact) return { file: exact.file, row: exact.row }
    const file = diff.files.findIndex(entry => previous && (entry.path === previous.path || entry.old_path === previous.path))
    return { file: Math.max(0, file), row: -1 }
  })
  const file = diff.files[position.file]
  const lines = file?.lines ?? []
  const start = Math.floor(Math.max(0, position.row) / reviewWindow) * reviewWindow
  const end = Math.min(start + reviewWindow, lines.length)
  const points = index.rows[position.file]
  const before = adjacentReviewPoint(index.points, position, -1)
  const after = adjacentReviewPoint(index.points, position, 1)
  const candidate = adjacentReviewPoint(index.candidates, position, 1) ?? index.candidates[0]

  // 只认可本页逐字段核实过的对象。返回预览、重新加载和卸载都不能让旧位置在差异尚未到达时继续生效。
  useLayoutEffect(() => {
    verified(exact ? selected : undefined)
    return () => verified(undefined)
  }, [exact, selected, verified])

  // 只滚动当前差异容器，防止跳到改动行时将评论框或操作栏挤出视口。旋转屏幕后按相同行号重新定位。
  useLayoutEffect(() => {
    const box = viewport.current
    if (!box) return
    const row = box.querySelector<HTMLElement>('[data-reading="true"]')
    if (!row) box.scrollTop = 0
    else if (row.offsetTop < box.scrollTop || row.offsetTop + row.offsetHeight > box.scrollTop + box.clientHeight) {
      box.scrollTop = Math.max(0, row.offsetTop - box.clientHeight / 3)
    }
  }, [position, narrow])

  if (!file) return <p>当前页没有文件，请返回上一页或在平台查看。</p>
  return <div ref={ref} className="min-w-0 space-y-2">
    <label className="block space-y-1">
      <span>本页文件 {position.file + 1} / {diff.files.length} · 可定位 {points.size} 行</span>
      <select aria-label="选择评审文件" className="ui-select min-h-10 w-full min-w-0 max-w-full" value={position.file}
        disabled={disabled} onChange={event => setPosition({ file: Number(event.target.value), row: -1 })}>
        {diff.files.map((entry, i) => <option key={i} value={i}>
          {i + 1}. {entry.path} · {index.rows[i].size} 行{index.candidates.some(item => item.file === i) && ' · 有候选'}
        </option>)}
      </select>
    </label>
    <p className="break-all font-medium">{file.old_path !== file.path && file.old_path + ' → '}{file.path}</p>
    <div className="flex flex-wrap items-center gap-2">
      <button type="button" className="ui-btn min-h-10" disabled={disabled || !before}
        onClick={() => before && setPosition(before)}>上一处改动</button>
      <button type="button" className="ui-btn min-h-10" disabled={disabled || !after}
        onClick={() => after && setPosition(after)}>下一处改动</button>
      {candidate && <button type="button" className="ui-btn min-h-10" disabled={disabled}
        onClick={() => setPosition({ file: candidate.file, row: candidate.row })}>定位候选（本页 {index.candidates.length} 处）</button>}
    </div>
    {lines.length > reviewWindow && <div className="flex flex-wrap items-center gap-2">
      <button type="button" className="ui-btn min-h-10" disabled={disabled || start === 0}
        onClick={() => setPosition({ file: position.file, row: start - reviewWindow })}>上一段</button>
      <span>差异第 {start + 1}–{end} 行，共 {lines.length} 行</span>
      <button type="button" className="ui-btn min-h-10" disabled={disabled || end === lines.length}
        onClick={() => setPosition({ file: position.file, row: end })}>下一段</button>
    </div>}
    <p className="text-muted">{narrow ? '上下文显示新行号，增删行标明新旧侧。' : '左列为旧行号，右列为新行号。'}点击增删行选择评论位置。</p>
    <div ref={viewport} className="relative max-h-64 overflow-auto rounded border border-hairline" tabIndex={0} role="region" aria-label="评审差异">
      {!lines.length && <p className="p-2 text-muted">无完整文本差异，请在平台核对。</p>}
      {lines.slice(start, end).map((row, offset) => {
        const i = start + offset
        const point = points.get(i)
        const reading = i === position.row
        const active = !!point && point === exact
        const style = 'flex w-full min-w-0 items-start gap-1 px-1 py-1 text-left font-mono leading-5 ' +
          (active ? 'bg-accent/15 font-bold' : row.kind === '-' ? 'bg-tone-error-soft' : row.kind === '+' ? 'bg-tone-ok-soft' : 'text-muted') +
          (reading ? ' ring-1 ring-inset ring-current' : '')
        const content = <>
          <Coordinates row={row} narrow={narrow} />
          <span className="min-w-0 flex-1 whitespace-pre-wrap break-all">
            {point?.candidate && <span className="mr-1 font-medium">候选</span>}
            {active && <span className="mr-1 font-medium">已选</span>}
            {row.kind}{row.text}
            {row.no_lf && <span className="ml-1 text-tone-warn">文件末尾无换行</span>}
          </span>
        </>
        if (!point) return <div key={i} className={style} data-reading={reading}>{content}</div>
        return <button type="button" key={i} className={style + (narrow ? ' min-h-11' : ' pointer-coarse:min-h-11')}
          data-reading={reading} disabled={disabled} aria-pressed={active}
          onClick={() => { setPosition(point); select(point.anchor) }}>{content}</button>
      })}
    </div>
    <div role="status" className="break-all">
      {selected && !exact && <p>旧位置与本页不一致，请重新选行。</p>}
      {exact && <p>评论位置 · {exact.anchor.path} · {exact.anchor.side === 'LEFT' ? '旧' : '新'}第 {exact.anchor.line} 行</p>}
      {position.row >= 0 && <p className="text-muted">阅读位置 · {file.path} · 差异第 {position.row + 1} 行</p>}
    </div>
    {exact && <div className="flex flex-wrap gap-2">
      <button type="button" className="ui-btn min-h-10" disabled={disabled}
        onClick={() => setPosition({ file: exact.file, row: exact.row })}>返回已选行</button>
      <button type="button" className="ui-btn min-h-10" disabled={disabled} onClick={() => select(undefined)}>清除选行</button>
    </div>}
  </div>
}
