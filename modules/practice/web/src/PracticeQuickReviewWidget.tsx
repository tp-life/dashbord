// 快速复习复用完整队列的筛选、翻面、评分、重学、撤销和本机补交，不在工作台抢占全局快捷键。
import { useCallback, useState } from 'react'
import { ReviewView } from './CardsViews'
import { useLiveEvent } from './runtime'

/** PracticeQuickReviewWidget 接收可选激活标记，返回工作台的卡片队列。隐藏时卸载并暂停读取，加载与提交失败在块内展示。 */
export function PracticeQuickReviewWidget({ active = true }: { active?: boolean }) {
  const [rev, setRev] = useState(0)
  /** reload 无参数，以递增序号触发队列重读，无返回值或存储写入。 */
  const reload = useCallback(() => setRev(n => n + 1), [])
  useLiveEvent(event => {
    if (active && (event.type === 'practice.changed' || event.type === 'reset')) reload()
  })
  return active ? <ReviewView compact filter="cards" rev={rev} onReload={reload} /> : null
}
