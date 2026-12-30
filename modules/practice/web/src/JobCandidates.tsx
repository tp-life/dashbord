// 本场面试的待确认卡片。只有本人点选轮次才创建临时表单，默认不复制回答，更不会取得录音、简历或转写草稿。
import { Card } from './runtime'
import type { JobTurn } from './jobModel'

export type JobCandidate = { turn: number; front: string; back: string }

/** JobCandidates 接收已答轮次、当前候选和变更回调，返回逐轮整理入口。候选始终按原始轮号排序，撤回选择直接移除本场草稿，无网络操作。 */
export function JobCandidates({ turns, cards, change }: {
  turns: JobTurn[]; cards: JobCandidate[]; change: (items: JobCandidate[]) => void
}) {
  /** edit 接收已有轮次和局部卡面，替换该条草稿，无返回值。禁止改动轮号以免把一轮的回答挂到另一轮。 */
  function edit(turn: number, patch: Partial<Pick<JobCandidate, 'front' | 'back'>>) {
    change(cards.map(card => card.turn === turn ? { ...card, ...patch } : card))
  }

  return <Card title={'整理待确认卡片 · ' + cards.length} description="可选。选中后可改写问题，填写核对过的答案。请移除简历、项目和个人敏感信息。">
    <div className="space-y-3">
      {turns.map((row, index) => {
        const turn = index + 1
        const current = cards.find(card => card.turn === turn)
        return <div key={turn} className="min-w-0 space-y-2">
          <label className="flex items-start gap-2">
            <input type="checkbox" aria-label={'第 ' + turn + ' 轮制卡'} checked={!!current} onChange={event => {
              if (!event.target.checked) change(cards.filter(card => card.turn !== turn))
              else change([...cards, { turn, front: row.prompt, back: '' }].sort((a, b) => a.turn - b.turn))
            }} />
            第 {turn} 轮 · {row.topic}
          </label>
          {current && <>
            <label className="block">问题<textarea className="ui-textarea w-full" rows={3} aria-label={'面试卡问题 ' + turn}
              value={current.front} maxLength={2000} onChange={event => edit(turn, { front: event.target.value })} /></label>
            <label className="block">核对后的答案<textarea className="ui-textarea w-full" rows={4} aria-label={'面试卡答案 ' + turn}
              placeholder="根据复盘重写答案，写清适用条件和验证办法" value={current.back} maxLength={4000}
              onChange={event => edit(turn, { back: event.target.value })} /></label>
            {!current.back && !!row.answer && <button className="ui-btn ui-btn-sm" onClick={() => edit(turn, { back: row.answer })}>带入第 {turn} 轮文字回答</button>}
          </>}
        </div>
      })}
      {!!cards.length && <p className="text-xs text-muted">随复盘保存到默认牌组的「待确认候选」，确认前不排入复习。沿用面试同步与备份授权，删除面试后卡片仍保留。取消勾选会清除本轮卡片草稿。</p>}
    </div>
  </Card>
}
