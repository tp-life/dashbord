/** 客观题核对共用训练时的四档自评文案。只渲染原版本的服务端结论，避免页面重判与历史成绩不同。 */
export const trainingGrades: Record<string, string> = { again: '没想起来', hard: '困难', good: '基本掌握', easy: '轻松' }

/** 客观核对只引用原选项标识或等价答案行号。没有正式交卷时接口不返回此对象。 */
export type ObjectiveCheck = {
  rule: string; matched: boolean; expected?: string; extra?: string; accepted?: number; total?: number
  limits?: string[]; raw: string; grade: string
}

/** ObjectiveFeedback 接收只读判分依据 check，返回可展开的正误、评分上限及自评差异，无请求或持久化错误。
 * 答案匹配与是否使用辅助分别呈现，以免把看过答案后的正确作答当成独立通过。 */
export function ObjectiveFeedback({ check }: { check: ObjectiveCheck }) {
  return <details className="rounded-lg border border-hairline p-2 text-sm">
    <summary className="cursor-pointer">核对客观判分 · {check.matched ? '答案匹配' : '答案不符'}</summary>
    <div className="mt-2 space-y-1">
      <p>{check.rule}</p>
      {check.expected && <p>应选但未选 · {Array.from(check.expected).join('、')}</p>}
      {check.extra && <p>选中但不应选 · {Array.from(check.extra).join('、')}</p>}
      {check.total && <p>共 {check.total} 个可接受答案 · {check.accepted ? '匹配第 ' + check.accepted + ' 行' : '均未匹配'}</p>}
      <p>自评 {trainingGrades[check.raw]} → 有效 {trainingGrades[check.grade]}</p>
      {check.limits?.length ? <ul className="list-inside list-disc">{check.limits.map(reason => <li key={reason}>{reason}</li>)}</ul> :
        <p>未记录辅助或超时，保留原自评。</p>}
      <p className="text-xs text-muted">按作答时的题目版本核对。修订题目后，历史作答仍保留原判分。</p>
    </div>
  </details>
}
