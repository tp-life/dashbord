/** 手工回报只在本机窗口中读取。服务端负责协议、权限与 Git 可达性检查，窗口确认回执仍对应手头的原件及工作树。 */
export type Review = {
  report: { version: number; task_id: string; base_sha: string; summary: string; files: string[] | null; commits: string[] | null; tests: string[] | null; pending: string[] | null; risks: string[] | null }
  level: string
  tree_version: string
  head: string
  revision: string
  files: string[]
  changes: { path: string; kind: 'A' | 'D' | 'M' | 'T'; reported: boolean; readable: boolean; outside?: boolean }[]
  directories?: string[]
  outside_claims?: string[]
  unmatched: string[]
  commits: string[]
  hidden: boolean
}
type Scope = { level: 'L1' | 'L2'; task: string; base: string; treeVersion: string; directories: string[] }
const fields = ['files', 'commits', 'tests', 'pending', 'risks'] as const

/** 接收原文字符串，返回是否在协议的字节预算内。多字节字符不能只按文本框长度计算，无异常。 */
export function fitsReport(raw: string) {
  return new TextEncoder().encode(raw).length <= 64000
}

/** 接收用户选择的本地文件（Blob），返回 UTF-8 原文。空文件、超限、无效编码或读取失败时抛出不含文件名的错误。
 * 不重新序列化，保留重复键与转义写法供服务端检查。读取本身不会上传或自动采纳回报。
 */
export async function readReportFile(file: Blob): Promise<string> {
  if (!file.size || file.size > 64000) throw new Error('请选择非空且不超过 64000 字节的 JSON 文件')
  let raw: string
  try {
    const data = await file.arrayBuffer()
    if (data.byteLength !== file.size) throw new Error('读取时文件已变化')
    raw = new TextDecoder('utf-8', { fatal: true }).decode(data)
  } catch {
    throw new Error('无法读取回报，请确认文件使用 UTF-8 编码')
  }
  // 此处只拦截损坏文件，避免覆盖已有草稿。解析结果立即丢弃，后续提交仍使用原始文本。
  try {
    if (!raw.trimStart().startsWith('{')) throw new Error()
    JSON.parse(raw)
  } catch {
    throw new Error('请选择包含单个回报对象的 JSON 文件')
  }
  return raw
}

/** 接收两个可能为空的回报字段，返回是否为顺序一致的字符串列表。兼容旧端缺少的可选数组，无异常。 */
function sameList(left: unknown, right: unknown) {
  if (left == null || right == null) return left == null && right == null
  return Array.isArray(left) && Array.isArray(right) && left.length === right.length &&
    left.every((item, i) => typeof item === 'string' && item === right[i])
}

/** 接收服务端核对结果、提交时的原文和本次任务范围，返回是否可以展示及勾选。缺项、格式错误或范围变化时返回假。
 * 仅在服务端已接受原文之后才解析本地副本用于比较。代理声明不能替代本机提交清单，未列出的本机提交也不能被勾选。
 */
export function matchesHandoffReview(view: Review, raw: string, scope: Scope): boolean {
  const report = view?.report
  if (!report || view.level !== scope.level || report.version !== 1 || report.task_id !== scope.task || report.base_sha !== scope.base ||
      !/^[a-f0-9]{64}$/.test(scope.treeVersion) || view.tree_version !== scope.treeVersion ||
      typeof view.revision !== 'string' || !/^[a-f0-9]{64}$/.test(view.revision) ||
      !sameList(view.directories ?? [], scope.directories) || !Array.isArray(view.changes) ||
      !Array.isArray(view.unmatched) || !Array.isArray(view.commits) || typeof view.hidden !== 'boolean') return false

  let original: Review['report']
  try { original = JSON.parse(raw) } catch { return false }
  if (original?.version !== report.version || original.task_id !== report.task_id || original.base_sha !== report.base_sha ||
      typeof report.summary !== 'string' || !report.summary.trim() || report.summary !== original.summary ||
      fields.some(key => !sameList(original[key], report[key]))) return false

  /** 接收提交标识，返回是否与起点使用相同长度的完整十六进制格式，不接受缩写或表达式。 */
  function validCommit(id: string) {
    return typeof id === 'string' && id.length === scope.base.length && /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(id)
  }
  const local = new Set(view.commits)
  if (!validCommit(scope.base) || !validCommit(view.head) || local.size !== view.commits.length ||
      !view.commits.every(validCommit) || local.has(scope.base) ||
      (view.head === scope.base ? local.size !== 0 : !local.has(view.head))) return false
  const reported = report.commits ?? []
  if (new Set(reported).size !== reported.length || !reported.every(id => local.has(id))) return false

  /** 接收已核实的仓库相对路径，返回是否在所有指定目录之外。没有指定目录时不推断越界。 */
  function outside(path: string) {
    return !!scope.directories.length && !scope.directories.some(dir => path.startsWith(dir + '/'))
  }
  const paths = new Set<string>()
  const claims = new Set(report.files ?? [])
  for (const change of view.changes) {
    if (!change || typeof change.path !== 'string' || !change.path || paths.has(change.path) ||
        !['A', 'D', 'M', 'T'].includes(change.kind) || typeof change.readable !== 'boolean' ||
        change.reported !== claims.has(change.path) || (change.outside ?? false) !== outside(change.path)) return false
    paths.add(change.path)
    claims.delete(change.path)
  }
  return sameList(view.files, [...paths]) && sameList(view.unmatched, [...claims]) && sameList(view.outside_claims ?? [], [...claims].filter(outside))
}
