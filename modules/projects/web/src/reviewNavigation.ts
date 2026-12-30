/** 评审导航仅索引当前页的服务端行坐标。序号是页面内位置，不能用于构造评论或代替平台版本。 */
import type { ProposalInput, RemotePR, ReviewReceipt, ReviewAnchor, ReviewDiff, ReviewIntent, ReviewLine, ReviewPreview } from './api'

export const reviewWindow = 80
export type ReviewPosition = { file: number; row: number }
export type ReviewPoint = ReviewPosition & { anchor: ReviewAnchor; candidate: boolean }

/** 接收 a、b（两个可选的评审坐标），返回是否是同一版本同一页的同一行，无异常。
 * 同一上下文可能在文件中重复，不能只比较行号或摘要。与服务端 FindReviewLine 的字段保持一致。
 */
export function sameReviewLine(a?: ReviewAnchor, b?: ReviewAnchor) {
  return !!a && !!b && a.version === b.version && a.head === b.head && a.base === b.base &&
    a.page === b.page && a.path === b.path && a.old_path === b.old_path &&
    a.side === b.side && a.line === b.line && a.context === b.context
}

/** 接收 ticket（原票据字符串）与 result（评审或建单结果），返回能否用它更新当前窗口，无异常。
 * 只有收到与原操作匹配的明确结果才能清理草稿或允许重新预览，旧服务缺字段时保留查询入口。 */
export function matchesReviewReceipt(ticket: string, result: ReviewReceipt): boolean {
  return !!ticket && result?.ticket === ticket && typeof result.message === 'string' && !!result.message.trim() &&
    ['ready', 'running', 'done', 'unknown', 'rejected'].includes(result.outcome)
}

/** 接收 project（项目 ID）、input（建单选择）、preview（远端预览），返回身份、标题与分支是否一致，无异常。
 * GitLab 会为远端草稿补上前缀。仅接受这一种已知变化，避免把另一份草稿的内容当成本次提交。 */
export function matchesProposalPreview(project: string, input: ProposalInput, preview: ReviewPreview): boolean {
  const proposal = input.proposal
  const prefix = preview?.provider === 'gitlab' && proposal.draft && !/^(draft:|\[draft\]|\(draft\))/i.test(proposal.title)
  return !!preview?.ticket && !!preview.login && preview.project_id === project && preview.source_key === input.source_key &&
    preview.action === 'create' && preview.number === 0 && preview.object_id === '' &&
    preview.title === (prefix ? 'Draft: ' : '') + proposal.title && preview.draft === proposal.draft &&
    preview.source_branch === proposal.source_branch && preview.target_branch === proposal.target_branch &&
    !!preview.base_sha && !!preview.head_sha && preview.head_sha !== preview.base_sha
}

/** 接收 project（项目 ID）、subject（RemotePR，列表选择）、intent（ReviewIntent，原始动作）及 preview（ReviewPreview，远端预览）。
 * 返回是否可以展示确认。方向、行号、检查摘要和票据必须属于本次选择，缺失或错位时保留草稿并要求重新核对。
 */
export function matchesReviewPreview(project: string, subject: RemotePR, intent: ReviewIntent, preview: ReviewPreview): boolean {
  if (!preview?.ticket || !preview.login || !preview.repo || !preview.base_sha ||
      preview.project_id !== project || preview.number !== subject.number || preview.action !== intent.action ||
      !intent.source_key || preview.source_key !== intent.source_key || preview.source_key !== subject.source_key ||
      !intent.object_id || preview.object_id !== intent.object_id || preview.object_id !== subject.object_id ||
      preview.head_sha !== intent.head_sha || preview.head_sha !== subject.head_sha ||
      preview.source_branch !== subject.source_branch || preview.target_branch !== subject.target_branch ||
      preview.draft !== !!subject.draft || preview.title !== subject.title) return false
  if (intent.action === 'inline') {
    return intent.anchor?.base === preview.base_sha && sameReviewLine(intent.anchor, preview.line?.anchor)
  }
  if (intent.action === 'approve' || intent.action === 'merge') {
    const policy = preview.policy
    return !!policy && !preview.draft && (intent.action !== 'merge' || preview.can_merge) &&
      policy.head === preview.head_sha && policy.base === preview.base_sha && policy.target === preview.target_branch
  }
  return !preview.line && !intent.anchor
}

/** 接收 row（原始行）、file（所属文件）、diff（当前平台响应）和 page（用户请求的页码）。
 * 返回可读的原始坐标或空值。缺失、截断或与显示侧不一致时只能阅读，禁止从显示文字补算坐标。
 */
function verifiedAnchor(row: ReviewLine, file: ReviewDiff['files'][number], diff: ReviewDiff, page: number) {
  const a = row.anchor
  if (!a || !a.version || !a.context || !a.path || !a.old_path || a.page !== page ||
      a.head !== diff.head || a.base !== diff.base || a.path !== file.path || a.old_path !== file.old_path ||
      !Number.isSafeInteger(a.line) || a.line < 1) return
  if (row.kind === '-' && a.side === 'LEFT' && a.line === row.old) return a
  if (row.kind === '+' && a.side === 'RIGHT' && a.line === row.new) return a
}

/** 接收 diff（当前差异页）、page（平台页码）及 previous（失效的原位置），返回按文件顺序排列的改动、候选及原行索引。
 * 重命名允许按旧路径找候选，同侧同上下文出现多次时逐条展示。重复文件坐标整组排除，不把顺序当作唯一性证明。
 */
export function reviewNavigation(diff: ReviewDiff, page: number, previous?: ReviewAnchor) {
  const points: ReviewPoint[] = []
  const candidates: ReviewPoint[] = []
  const rows = diff.files.map(() => new Map<number, ReviewPoint>())
  const counts = new Map<string, number>()
  for (const file of diff.files) counts.set(file.path, (counts.get(file.path) ?? 0) + 1)
  for (const [file, entry] of diff.files.entries()) {
    if (counts.get(entry.path) !== 1 || !entry.lines) continue
    const unique = new Map<string, ReviewPoint | null>()
    for (const [row, line] of entry.lines.entries()) {
      const anchor = verifiedAnchor(line, entry, diff, page)
      if (!anchor) continue
      const key = anchor.side + ':' + anchor.line
      const candidate = !!previous && (anchor.path === previous.path || anchor.old_path === previous.path) &&
        anchor.side === previous.side && anchor.context === previous.context
      unique.set(key, unique.has(key) ? null : { file, row, anchor, candidate })
    }
    for (const point of unique.values()) {
      if (!point) continue
      points.push(point)
      rows[file].set(point.row, point)
      if (point.candidate) candidates.push(point)
    }
  }
  return { points, candidates, rows }
}

/** 接收 points（本页已排序位置）、current（当前阅读位置）及 direction（前后方向）。
 * 返回最近的前项或后项，抵达边界时返回空值，不自动翻平台页或改变当前评论目标。
 */
export function adjacentReviewPoint(points: ReviewPoint[], current: ReviewPosition, direction: -1 | 1) {
  for (let i = direction > 0 ? 0 : points.length - 1; i >= 0 && i < points.length; i += direction) {
    const point = points[i]
    const distance = point.file - current.file || point.row - current.row
    if (direction * distance > 0) return point
  }
}
