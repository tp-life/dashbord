import { useState } from 'react'
import { AdviceList, useHomeAdvice, type Advice } from './Advice'
import { Card, Notice, useLiveEvent } from './runtime'

/** adviceEmpty 接收已授权的首页快照，返回当前无建议的原因。只展示策略状态，不回显已撤销授权的学习内容，无外部错误。 */
function adviceEmpty(data: Advice) {
  if (data.policy.incomplete) return '提醒设置正在同步，暂不展示建议。'
  if (data.policy.level === 'silent') return '已开启静默模式，可在私人导师页手动查看。'
  if (!data.policy.personalized) return '已关闭个性化建议，可在学习设置中调整。'
  return data.hold ? data.hold + '，暂不展示建议。' : '当前没有需要处理的建议。'
}

/** PracticeAdviceWidget 接收首页前台标记 active，返回可选的导师建议组件。请求失败保留手动重试，点击入口仅导航。 */
export function PracticeAdviceWidget({ active = true }: { active?: boolean }) {
  const [rev, setRev] = useState(0)
  const result = useHomeAdvice(rev, active)
  /** refresh 无参数，立即撤下旧快照并安排刷新，无返回值。权限与考试状态由服务端重新核对。 */
  function refresh() { setRev(n => n + 1) }
  useLiveEvent(event => {
    if (active && (event.type === 'practice.changed' || event.type === 'reset')) refresh()
  })
  if (!active) return null
  const data = result?.data
  return <Card title="导师建议" description="依据本地学习记录整理，不调用模型。"
    actions={<a href="#practice/tutor" className="ui-btn ui-btn-sm">私人导师</a>}>
    {result?.failed ? <Notice tone="warn">暂时无法读取建议。<button type="button" className="underline" onClick={refresh}>重试</button></Notice>
      : !data ? <div className="ui-skeleton h-12 rounded-lg" />
        : data.tips.length ? <AdviceList tips={data.tips.slice(0, 3)} />
          : <p className="text-sm text-muted">{adviceEmpty(data)}</p>}
    <div className="mt-3 flex flex-wrap justify-between gap-2 border-t border-hairline pt-2 text-xs text-muted">
      <a href="#practice/today">今日计划</a>
      <a href="#practice/settings">学习设置</a>
    </div>
  </Card>
}
