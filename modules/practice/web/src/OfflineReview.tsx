/** 独立离线页只展示已下载的复习单元。翻面、手势与撤销历史属于当前解锁会话，操作回执由正式评分队列负责。 */
import { useRef, useState, type KeyboardEvent } from 'react'
import { DoubtButton, doubtReasons } from './ReviewDoubts'
import { Card, Notice } from './runtime'
import type { DeckCopy, DownloadUnit } from './reviewDownload'
import type { RatingOperation, useReviewOutbox } from './reviewOutbox'
import { useReviewSwipe } from './reviewSwipe'
import { renderClozeFront } from './shared'
import { acceptsStudyKey } from './studyKeys'

const grades = { again: '忘了', hard: '模糊', good: '想起', easy: '秒答' }
const order = Object.keys(grades) as (keyof typeof grades)[]

/** matches 接收当前下载单元和正式操作，返回是否同一版本的同一挖空。旧卡的评分和撤销不改变新版本的可见性。 */
function matches(unit: DownloadUnit, op: RatingOperation) {
  return !op.step && op.card === unit.card.id && op.cloze === unit.cloze && op.base.version === unit.version
}

/** OfflineReview 接收下载副本、本机队列就绪状态、错误与评分接口，返回单卡回忆面板。被拒操作留待联网核对，不能由撤销掩盖。 */
export function OfflineReview({ deck, ready, error, reviews }: {
  deck?: DeckCopy; ready: boolean; error: string; reviews: ReturnType<typeof useReviewOutbox>
}) {
  const [answer, reveal] = useState('')
  const [busy, wait] = useState(false)
  const [problem, report] = useState('')
  const [last, remember] = useState<RatingOperation>()
  const locked = useRef(false)
  const panel = useRef<HTMLDivElement>(null)
  const { pending, issue, message } = reviews
  // 先对消尚未补交的撤销，再决定是否派发原卡。操作仍按原号依次补交，避免回执丢失后重复评分。
  const undone = new Set(pending.entries.filter(({ op }) => op.undo && !op.rejected).map(({ op }) => op.id))
  const units = deck?.units.filter(u => !pending.entries.some(({ op }) => !op.doubt && !op.undo && !undone.has(op.id) && matches(u, op))) ?? []
  const unit = units[0]
  const id = unit ? JSON.stringify([unit.card.id, unit.version, unit.cloze]) : ''
  const revealed = !!id && answer === id
  const canUndo = last && !pending.entries.some(({ op }) => op.id === last.id && (op.rejected || op.undo))
  const swipe = useReviewSwipe(id, ready && revealed && !busy, grade => void act(grade))

  /** act 接收四档等级或撤销意图，等待加密落盘后再翻到下一张。手势、按键和按钮共用同步互斥，写失败保留当前状态。 */
  async function act(action: keyof typeof grades | 'undo') {
    if (locked.current || !ready) return
    locked.current = true
    wait(true); report('')
    try {
      if (action === 'undo') {
        if (!last || !canUndo) return
        await reviews.undo(last)
        remember(undefined)
      } else {
        if (!unit || !revealed) return
        remember(await reviews.rate(unit, action))
      }
      reveal('')
      panel.current?.focus({ preventScroll: true })
    } catch { report('操作未能保存，请检查离线授权和本机存储。') }
    finally { locked.current = false; wait(false) }
  }

  /** key 接收复习区键盘事件。只在面板内翻面、评分与撤销，输入法组合态、按钮原生激活和同页其他表单不受影响。 */
  function key(event: KeyboardEvent<HTMLDivElement>) {
    if (!ready || locked.current || event.shiftKey || !acceptsStudyKey(event.nativeEvent)) return
    if (event.code === 'Space' && unit) {
      event.preventDefault()
      reveal(revealed ? '' : id)
    } else if (event.key === 'z' && canUndo) {
      event.preventDefault()
      void act('undo')
    } else if (revealed && /^[1-4]$/.test(event.key)) {
      event.preventDefault()
      void act(order[Number(event.key) - 1])
    }
  }

  return <Card title="离线复习" description={'剩余 ' + units.length + ' 个单元 · 待确认 ' + pending.entries.length + ' 条'}>
    <div ref={panel} tabIndex={0} role="group" aria-label="离线卡片" onKeyDown={key} className="space-y-3 rounded-xl text-sm">
      {(error || problem || message) && <Notice tone="error">{error || problem || message}</Notice>}
      {pending.broken > 0 && <p>{pending.broken} 条本机操作无法解密，已保留原件。</p>}
      {issue && <p>需要联网到复习队列核对 · {issue.reason}</p>}
      {pending.entries.some(e => e.op.doubt) && <details>
        <summary>待补交疑问 {pending.entries.filter(e => e.op.doubt).length} 条</summary>
        <ul>{pending.entries.map(({ op }) => op.doubt && <li key={op.id + String(op.doubt.solved)}>
          {new Date(op.doubt.order).toLocaleString()} · {doubtReasons[op.doubt.reason]}
          {op.cloze > 0 && ' · 空 ' + op.cloze}{op.doubt.solved && ' · 已解决'}
        </li>)}</ul>
        <p>联网后可在复习队列核对原卡。</p>
      </details>}
      {!ready ? <p>正在读取本机记录…</p> : !unit ? <p>{deck ? '已练完本次下载。' : '本机没有可用的复习卡。联网后可从今日页下载。'}</p> : <>
        <div {...swipe} className="space-y-3 whitespace-pre-wrap break-words rounded-xl bg-surface-subtle p-4">
          <p className="font-medium">{renderClozeFront(unit.card.front, unit.cloze, revealed)}</p>
          {revealed && <p className="border-t border-hairline pt-3">{unit.card.back}</p>}
        </div>
        {revealed ? <>
          <p className="text-xs text-muted">卡面左滑忘了，右滑想起。也可按 1 至 4 选择评分。</p>
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">{order.map(g =>
            <button className="ui-btn min-h-11" key={g} disabled={busy} onClick={() => void act(g)}>{grades[g]}</button>)}</div>
        </> : <button className="ui-btn ui-btn-primary min-h-11" onClick={() => { reveal(id); panel.current?.focus({ preventScroll: true }) }}>显示答案</button>}
        <DoubtButton key={id} unit={unit} mark={reviews.mark} pending={pending} />
      </>}
      {canUndo && <button className="ui-btn ml-2 min-h-11" disabled={busy} onClick={() => void act('undo')}>撤销上次评分</button>}
      {(unit || canUndo) && <p className="text-xs text-muted">聚焦卡片后按空格翻面，按 Z 撤销本页上次评分。已从下载中移除的卡片可联网重新下载。</p>}
    </div>
  </Card>
}
