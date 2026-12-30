/** 发布中心与仓库预览间只传递已选计划。目标摘要、提交和平台选项共同决定身份，不使用版本号猜测。 */
import type { ReleaseCenterData, ReleaseEntry, ReleaseExecution, ReleaseInput, ReleaseIntent, ReleasePlan, ReleaseReceipt } from './api'

/** 接收 project（string，项目标识）及 plan（ReleasePlan，预览响应），返回同项目快照。
 * 旧服务端缺少来源证明或历史计划混入其他项目时抛错，禁止将说明填入当前表单。 */
export function checkReleasePreview(project: string, plan: ReleasePlan): ReleasePlan {
  const digest = /^[0-9a-f]{64}$/
  const sha = /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/
  const error = new ReleaseSnapshotError('版本预览不完整或项目不一致，请刷新并核对服务端版本')
  if (!project || plan?.project_id !== project || typeof plan.source_key !== 'string' || !digest.test(plan.source_key) ||
      typeof plan.target !== 'string' || !digest.test(plan.target) || typeof plan.head_sha !== 'string' || !sha.test(plan.head_sha) ||
      typeof plan.branch !== 'string' || !Array.isArray(plan.tags) || !Array.isArray(plan.tag_workflows) ||
      !Array.isArray(plan.history) || !plan.suggestions || typeof plan.changelog !== 'string' ||
      typeof plan.suggested !== 'string' || typeof plan.can_release !== 'boolean') throw error
  for (const item of plan.history) {
    if (item?.project_id !== project || typeof item.target !== 'string' || !digest.test(item.target) ||
        typeof item.sha !== 'string' || !sha.test(item.sha) || typeof item.version !== 'string' || !validReleaseVersion(item.version) ||
        typeof item.notes !== 'string' || !validOptions(item)) throw error
  }
  return plan
}

/** 接收 project（项目）、input（本次提交的意图）、receipt（响应）与 id（服务端计划标识）。
 * 无返回值。旧宿主或响应错位时结果未明，只能刷新核对，不能把另一个版本的步骤显示为当前成功。
 */
export function checkReleaseReceipt(project: string, input: ReleaseInput, receipt: ReleaseReceipt, id: string) {
  if (!input.request_id || receipt?.request_id !== input.request_id ||
      typeof id !== 'string' || !/^[0-9a-f]{64}$/.test(id) || receipt.project_id !== project || receipt.target !== input.target ||
      receipt.sha !== input.sha || receipt.tag !== input.version) throw new Error('发布回执与当前计划不一致，请先刷新发布中心核对')
}

/** 接收 project（string，当前项目）、input（ReleaseInput，确认参数）与 result（ReleaseExecution，执行结果）。
 * 无返回值。步骤数、错误或链接与请求不符时抛错，保留原始输入供用户核对，禁止自动补发。 */
export function checkReleaseExecution(project: string, input: ReleaseInput, result: ReleaseExecution): void {
  checkReleaseReceipt(project, input, result, result?.plan_id)
  const expected = 1 + Number(input.push) + Number(input.create_release)
  const { ok, steps, error, release_url: link } = result
  // 最后一个步骤可能已经完成但保存本机回执失败，此时仍要显示失败和服务端给出的全部已核实步骤。
  if (typeof ok !== 'boolean' || !Array.isArray(steps) || steps.length > expected ||
      steps.some(step => typeof step !== 'string' || !step.trim()) ||
      (ok ? steps.length !== expected || error !== undefined : typeof error !== 'string' || !error.trim())) {
    throw new Error('发布步骤不完整，请刷新发布中心核对')
  }
  if (link !== undefined) {
    const url = typeof link === 'string' && URL.canParse(link) ? new URL(link) : null
    if (!ok || !input.create_release || !url || !['http:', 'https:'].includes(url.protocol) || url.username || url.password) {
      throw new Error('平台链接与发布结果不一致，请刷新发布中心核对')
    }
  }
}

/** 接收原始预览 baseline、最新快照 fresh 与可选的续办计划 saved。返回必须阻断的原因或空串，绝不改写草稿。 */
export function refreshedReleaseProblem(baseline: ReleasePlan, fresh: ReleasePlan, saved?: ReleaseIntent): string {
  if (!baseline.source_key || baseline.source_key !== fresh.source_key || baseline.target !== fresh.target ||
      baseline.provider !== fresh.provider) return '仓库或账号已变化，请保留需要的说明并重新打开预览。'
  if (baseline.head_sha !== fresh.head_sha || baseline.branch !== fresh.branch) return '当前分支或 HEAD 已变化，请重新打开预览并确认目标提交。'
  return saved ? resumeProblem(saved, fresh) : ''
}

/** 计划快照校验失败后必须丢弃旧正文。单独标识协议错误，以便与临时网络中断区分。 */
export class ReleaseSnapshotError extends Error {}

/** 接收 plan（ReleaseIntent，版本选项），返回开关类型及依赖关系是否有效。无异常，缺失开关视为无效。 */
function validOptions(plan: ReleaseIntent): boolean {
  return typeof plan.push === 'boolean' && typeof plan.create_release === 'boolean' &&
    typeof plan.draft === 'boolean' && typeof plan.prerelease === 'boolean' &&
    (!plan.create_release || plan.push) && (!(plan.draft || plan.prerelease) || plan.create_release)
}

/** 接收 entry（ReleaseEntry，本机发布投影），返回计划选项与回执是否符合协议。字段缺失或互相冲突时返回假，无异常。
 * 页面只能展示与计划、标签证据相符的历史状态，不能因字符串形式的假值或孤立的平台状态宣告已发布。 */
function consistentEvidence(entry: ReleaseEntry): boolean {
  const { plan, local, remote, platform, state, verified_at, conflict } = entry
  if (typeof local !== 'boolean' || typeof remote !== 'boolean' ||
      !validOptions(plan) ||
      (conflict !== undefined && typeof conflict !== 'boolean') ||
      (verified_at !== undefined && (typeof verified_at !== 'string' || !local))) return false
  // 旧设备没有核实时间时可保留回执。服务端发现归属冲突时只发送无步骤证据的 unknown，正文仍允许只读。
  if (!local) return !remote && platform === undefined && (state === 'planned' || state === 'unknown')
  if (!remote) return platform === undefined && state === 'local'
  if (!plan.push) return false
  if (platform === undefined) return state === 'remote'
  if (!plan.create_release) return false
  if (platform === 'pending') return state === 'pending'
  // 预发布草稿仍是草稿，不能依据预发布标记推断平台已经公开。
  return platform === 'done' && state === (plan.draft ? 'draft' : plan.prerelease ? 'prerelease' : 'published')
}

/** 接收 project（项目标识）、selected（选中计划或空串）和 data（本机计划列表），返回核实后的同一份快照。
 * 空列表也必须匹配项目。计划删除时允许不返回正文，归属、重复身份或正文错位则拒绝整批数据，防止误用另一提交。
 */
export function checkReleaseCenter(project: string, selected: string, data: ReleaseCenterData): ReleaseCenterData {
  const keys = new Set<string>()
  const digest = /^[0-9a-f]{64}$/
  const mismatch = new ReleaseSnapshotError('版本计划归属或回执不一致，请刷新记录')
  if (!project || data?.project_id !== project || !Array.isArray(data.entries) ||
      !Number.isSafeInteger(data.unreadable) || data.unreadable < 0 ||
      (data.selected !== undefined && typeof data.selected !== 'string')) throw mismatch
  for (const entry of data.entries) {
    if (!entry?.plan) throw mismatch
    const { id, plan } = entry
    // 正则会把单元素数组自动转成字符串，必须先验证类型，避免校验通过后在筛选或导航时误用。
    if (typeof id !== 'string' || !digest.test(id) || keys.has(id) || plan.project_id !== project ||
        typeof plan.target !== 'string' || !digest.test(plan.target) ||
        typeof plan.sha !== 'string' || !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(plan.sha) ||
        typeof plan.version !== 'string' || !validReleaseVersion(plan.version) ||
        typeof plan.notes !== 'string' || (id !== selected && plan.notes !== '') || !consistentEvidence(entry)) throw mismatch
    keys.add(id)
  }
  if ((data.selected ?? '') !== (keys.has(selected) ? selected : '')) throw mismatch
  return data
}

/** 接收 saved（用户选中的完整计划）和 preview（刚取得的仓库预览），返回不可复用原因或空串。无异常或自动写入。 */
export function resumeProblem(saved: ReleaseIntent, preview: ReleasePlan): string {
  if (!preview.target || saved.target !== preview.target) return '当前仓库目标与计划不同，请核对项目绑定。'
  const found = preview.history?.some(item =>
    item.target === saved.target && item.sha === saved.sha && item.version === saved.version &&
    item.notes === saved.notes && item.push === saved.push && item.create_release === saved.create_release &&
    item.draft === saved.draft && item.prerelease === saved.prerelease)
  if (!found) return '计划已变更或移除，请回到发布中心刷新。'
  if (preview.provider === 'gitlab' && (saved.draft || saved.prerelease)) return '当前平台无法保留计划中的草稿或预发布选项。'
  return ''
}

/** 接收 plan（计划），返回目标动作的文字描述，缺少回执时仍只描述计划，无异常。 */
export function releaseGoal(plan: ReleaseIntent): string {
  if (!plan.push) return '本机标签'
  if (!plan.create_release) return '推送标签'
  if (plan.draft) return plan.prerelease ? '预发布草稿' : '平台草稿'
  return plan.prerelease ? '平台预发布' : '平台正式版'
}

/** 接收 version（原样标签），返回是否满足发布端的 SemVer 与 Git 标签限制，无异常。构建元数据允许前导零。 */
export function validReleaseVersion(version: string): boolean {
  if (version.length > 240 || version.endsWith('.lock')) return false
  const match = /^v?(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$/.exec(version)
  return !!match && !match[1]?.split('.').some(part => /^0\d+$/.test(part))
}

/** 接收 version（当前草稿），返回下一预发布标签或空串。保留构建元数据，长数字用整数运算避免舍入产生同名版本。 */
export function nextPrerelease(version: string): string {
  if (!validReleaseVersion(version)) return ''
  const [core, metadata] = version.split('+')
  const index = core.indexOf('-')
  const parts = index < 0 ? ['rc'] : core.slice(index + 1).split('.')
  const last = parts[parts.length - 1]
  if (/^\d+$/.test(last)) parts[parts.length - 1] = String(BigInt(last) + BigInt(1))
  else parts.push('1')
  const result = (index < 0 ? core : core.slice(0, index)) + '-' + parts.join('.') + (metadata ? '+' + metadata : '')
  return validReleaseVersion(result) ? result : ''
}
