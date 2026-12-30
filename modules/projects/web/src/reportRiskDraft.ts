/** 报告草稿只记住用户最近一次主动采纳的数字摘要和来源版本，不保存任务或活动明细。 */
export type AdoptedRisk = { candidate: string; revision: string }

/** 接收 text（可编辑的处置说明）与 adopted（曾采纳的整期摘要），返回仍完整保留的摘要或空值，无异常。
 * 允许在前后补充人工处置。改写数字后按人工文字处理，撤销编辑恢复原句时也恢复核对要求。
 */
export function retainedRisk(text: string, adopted?: AdoptedRisk) {
  return adopted?.candidate && text.includes(adopted.candidate) ? adopted : undefined
}

/** 接收 text（现有处置说明）、previous（原采纳记录）和 next（用户刚确认的新摘要）。
 * 返回替换或追加后的说明，无异常。仅替换明确采纳且仍原样存在的句子，不能覆盖人工修订或重复追加相同摘要。
 */
export function applyRisk(text: string, previous: AdoptedRisk | undefined, next: AdoptedRisk): string {
  const retained = retainedRisk(text, previous)
  if (retained) return text.replace(retained.candidate, next.candidate)
  if (text.includes(next.candidate)) return text
  return text + (text ? '\n' : '') + '- ' + next.candidate
}
