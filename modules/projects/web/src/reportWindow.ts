/** 规则报告的请求范围只用于本次预览与复读。人工反思和采纳的证据均不进入范围回显。 */
export type ReportRange = {
  kind: string; day: string; end: string; zone: string; iteration: string; plan?: string; base?: string
  verify_only?: boolean; verify_risks?: boolean
}
export type ReportWindow = {
  project_id?: string; draft_scope?: string; range?: ReportRange; tree_scope?: string; source_revision?: string
}

/** 接收 result（报告回执）、project（入口项目编号）与 input（发送时选定的范围），返回回执能否展示。
 * 旧服务没有窗口字段，仍可独立预览。只要提供了新版字段，就必须完整匹配，不能将缺失的版本降为旧版。
 */
export function matchesReportWindow(result: ReportWindow, project: string, input: ReportRange): boolean {
  if (!result || !project) return false
  if (result.project_id === undefined && result.range === undefined && result.draft_scope === undefined) return true
  const range = result.range
  if (!range || result.project_id !== project || ![result.draft_scope, result.source_revision, result.tree_scope]
    .every(value => typeof value === 'string' && /^[a-f0-9]{64}$/.test(value))) return false
  // 服务器省略空版本与关闭的复读标识。只有字段缺失可解释成默认值，拒绝错误类型和空对象。
  return range.kind === input.kind && range.day === input.day && range.end === input.end &&
    range.zone === input.zone && range.iteration === input.iteration &&
    (range.plan === undefined ? '' : range.plan) === input.plan && (range.base === undefined ? '' : range.base) === input.base &&
    (range.verify_only === undefined ? false : range.verify_only) === input.verify_only &&
    (range.verify_risks === undefined ? false : range.verify_risks) === input.verify_risks
}
