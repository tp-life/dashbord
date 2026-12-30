/** 甘特图预览和批准共用同一份清单校验。仅核对本次编辑的任务范围，顺延计算由项目服务端负责。 */
export type Span = { start: string; end: string }
export type Proposal = { token: string; changes: { id: string; before: Span | null; after: Span | null }[] }
type VisibleTask = { closed: boolean; span: Span | null }

/** 接收 a、b（含首尾的日期范围，空值表示未计划），返回两者是否一致。缺失字段不能视为明确清空。 */
function sameSpan(a: Span | null, b: Span | null) {
  return a === null || b === null ? a === b : !!a && !!b && a.start === b.start && a.end === b.end
}

/** 接收 result（回执）、rows（本次可见任务）、id（手工调整项）、target（目标区间或清空）、
 * cascade（是否批准顺延）和 approved（此前展示的提案）。无返回值，范围或版本不一致时抛错，禁止继续确认。
 */
export function verifyTimelineReceipt(result: Proposal, rows: ReadonlyMap<string, VisibleTask>, id: string,
  target: Span | null, cascade: boolean, approved?: Proposal) {
  // 首项必须是手工调整项。清空或未勾选顺延时，任何额外任务都超出了用户批准范围。
  const first = result?.changes?.[0]
  if (typeof result?.token !== 'string' || !result.token.trim() || !Array.isArray(result.changes) ||
    !first || first.id !== id || !sameSpan(first.after, target) ||
    ((!cascade || !target) && result.changes.length !== 1) ||
    (approved && (approved.token !== result.token || approved.changes.length !== result.changes.length))) {
    throw new Error('改期清单与本次选择不符，请刷新计划。')
  }
  // 每个后继必须是可见、未结束且已有计划的不同任务。回执要逐项匹配此前展示的顺序及调整前后日期。
  const seen = new Set<string>()
  for (const [index, change] of result.changes.entries()) {
    const row = rows.get(change?.id)
    const prior = approved?.changes[index]
    if (!row || row.closed || seen.has(change.id) || !sameSpan(row.span, change.before) ||
      (index > 0 && (!row.span || !change.after?.start || !change.after.end || change.after.start > change.after.end)) ||
      (prior && (change.id !== prior.id || !sameSpan(change.before, prior.before) || !sameSpan(change.after, prior.after)))) {
      throw new Error('改期明细与可见任务不符，请刷新计划。')
    }
    seen.add(change.id)
  }
}
