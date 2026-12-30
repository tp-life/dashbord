/** 发布中心与仓库预览间只传递已选计划。目标摘要、提交和平台选项共同决定身份，不使用版本号猜测。 */
import type { ReleaseIntent, ReleasePlan } from './api'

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
