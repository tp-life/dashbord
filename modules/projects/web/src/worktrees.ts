/** 本机工作树的请求与回执。浏览器只保留当前面板中的快照，不缓存路径、进程、端口或执行批准。 */
import { api } from './runtime'
import type { Script, ScriptRun } from './api'
import type { TaskTree, TaskWorkspace } from './taskWorkspace'

export type TreeRow = TaskTree & {
  main: boolean; current: boolean; locked: boolean; changes: number; untracked: number; ignored: number
  port: number; occupied: boolean; tasks: string[] | null; pids: number[] | null
  scripts: Script[] | null; runs: ScriptRun[] | null; blockers: string[]; problem?: string
}
export type TreeCatalog = Pick<TaskWorkspace, 'base' | 'branches'> & {
  target: string; processes_known: boolean; rows: TreeRow[]
}
export type TreeChoice =
  | { action: 'checkout' | 'worktree'; name: string; directory: string; start: string; start_head: string; port: number }
  | { action: 'remove'; tree: TaskTree }
  | { action: 'open'; tree: TaskTree; editor: string }
  | { action: 'port'; tree: TaskTree; port: number }
  | { action: 'run'; tree: TaskTree; script_id: string }
type Request = TreeChoice & Pick<TaskWorkspace, 'base'>
export type TreePreview = {
  request: Request
  plan: { tree: TaskTree; command?: string; target?: string; port: number; token: string }
}

/** 由 id（项目标识）生成模块内请求前缀，返回字符串，无外部调用或错误。 */
function base(id: string) {
  return '/api/projects-hub/' + encodeURIComponent(id)
}

/** 以 id（项目）及 signal（取消信号）获取设备清单，返回本机投影。绑定不可用或超时由调用方面板提示。 */
export function listTrees(id: string, signal: AbortSignal) {
  return api<TreeCatalog>(base(id) + '/git/worktrees', { signal, cache: 'no-store', timeoutMs: 32000 })
}

/** 接收 catalog（用户看到的工作树清单）、choice（本次动作）及 plan（服务端预览），无返回值。
 * 真实目录、命令和端口共同决定运行目标。清单之后发生的变更需要重新预览，不能静默换成另一工作树的命令。 */
function verifyPlan(catalog: TreeCatalog, choice: TreeChoice, plan: TreePreview['plan']) {
  const invalid = new Error('工作树预览与当前选择不符，请刷新后重新选择')
  if (typeof plan?.token !== 'string' || !/^[a-f0-9]{64}$/.test(plan.token) || !plan.tree?.path ||
    !Number.isSafeInteger(plan.port) || (plan.port !== 0 && (plan.port < 1024 || plan.port > 65535))) throw invalid
  if (!('tree' in choice)) {
    // 新目录还没有清单行，只允许宿主选择绑定目录的同级位置。起点必须是用户点选时的完整提交。
    const root = catalog.base.root
    const split = root.lastIndexOf(root.startsWith('/') ? '/' : '\\')
    if (split < 0 || plan.tree.path !== root.slice(0, split + 1) + choice.directory ||
      plan.tree.branch !== choice.name || plan.tree.head !== choice.start_head || plan.port !== choice.port) throw invalid
    return
  }
  const row = catalog.rows.find(item => item.path === choice.tree.path)
  if (!row || row.problem || plan.tree.path !== row.path || plan.tree.branch !== row.branch ||
    plan.tree.head !== row.head || plan.port !== (choice.action === 'port' ? choice.port : row.port)) throw invalid
  if (choice.action === 'remove' && (!catalog.target || plan.target !== catalog.target || row.blockers.length)) throw invalid
  if (choice.action === 'run') {
    const script = row.scripts?.find(item => item.id === choice.script_id)
    if (!script?.command || plan.command !== script.command) throw invalid
  }
}

/** 输入 id（项目）、catalog（原清单）、choice（操作选择）与 signal（取消信号），返回核对后的确认内容。阻断或过期时拒绝。 */
export async function previewTree(id: string, catalog: TreeCatalog, choice: TreeChoice, signal: AbortSignal): Promise<TreePreview> {
  const request = { base: catalog.base, ...choice }
  const plan = await api<TreePreview['plan']>(base(id) + '/git/worktrees/preview', {
    signal, method: 'POST', body: JSON.stringify(request), timeoutMs: 32000,
  })
  verifyPlan(catalog, choice, plan)
  return { request, plan }
}

/** 输入 id（项目）和 preview（已确认预览），返回可选的运行标识。错位回执不能打开另一运行的控制台，写入不自动重发。 */
export async function applyTree(id: string, preview: TreePreview) {
  const body = { ...preview.request, token: preview.plan.token }
  if (body.action === 'run') {
    const run = await api<ScriptRun>(base(id) + '/scripts/run', {
      method: 'POST', body: JSON.stringify({ worktree: body }), timeoutMs: 45000,
    })
    // 未设端口时宿主省略零值。快速退出也可产生有效运行记录，不能用是否仍在运行来判断身份。
    if (typeof run?.id !== 'string' || !run.id.trim() || run.project_id !== id || run.script_id !== body.script_id ||
      run.worktree !== body.tree.path || (run.port ?? 0) !== preview.plan.port || run.command !== preview.plan.command) {
      throw new Error('命令回执与确认的工作树不符')
    }
    return run.id
  }
  const result = await api<{ ok: boolean }>(base(id) + '/git/worktrees', {
    method: 'POST', body: JSON.stringify(body), timeoutMs: 45000,
  })
  if (result?.ok !== true) throw new Error('工作树操作回执不完整，请刷新后核对')
}
