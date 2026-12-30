// 填空编号核对与编辑器使用同一份草案。只展示服务端计算的结果，客户端不自行猜测或移动历史评分。
import type { ClozePreview } from './api'

/** ClozeEdit 接收当前草案的只读对照对象，返回原编号评分、草案对应关系与保留方案。旧格式无可用编号时仍显示总数，不抛异常。 */
export function ClozeEdit({ plan }: { plan: ClozePreview }) {
  return (
    <section className="mt-3 space-y-2 rounded-lg border border-line p-3 text-sm" aria-live="polite">
      <h3 className="font-medium">核对挖空与复习记录</h3>
      <p>原卡有 {plan.total} 次有效评分。{plan.reason || '答案组没有变化，可以按原编号继续复习。'}</p>
      <div className="grid max-h-40 gap-3 overflow-auto break-words sm:grid-cols-2">
        <div>
          <h4 className="text-muted">原卡</h4>
          {plan.before?.map(group => <p key={group.number}>
            c{group.number} · {group.answers.join('、')}（{plan.reviews[group.number] || 0} 次）
          </p>) ?? <p>无可核对的挖空编号</p>}
        </div>
        <div>
          <h4 className="text-muted">本次编辑</h4>
          {plan.after?.map(group => <p key={group.number}>
            c{group.number} · {group.answers.join('、')}（{group.previous ? `原 c${group.previous}` : '未匹配'}）
          </p>) ?? <p>改为整卡复习</p>}
        </div>
      </div>
      {plan.preserved && <div>
        <h4 className="text-muted">保留排期后的正面</h4>
        <pre className="max-h-32 overflow-auto whitespace-pre-wrap break-words font-sans">{plan.preserved}</pre>
      </div>}
      <p className="text-muted">另存新卡会使用你填写的编号，独立安排复习。原卡、评分和复习状态保持不变。</p>
    </section>
  )
}
