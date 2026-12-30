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

/** 输入 id（项目）、request（原基线及动作）与 signal（取消信号），返回服务端确认内容。阻断或过期时拒绝。 */
export async function previewTree(id: string, request: Request, signal: AbortSignal): Promise<TreePreview> {
  const plan = await api<TreePreview['plan']>(base(id) + '/git/worktrees/preview', {
    signal, method: 'POST', body: JSON.stringify(request), timeoutMs: 32000,
  })
  return { request, plan }
}

/** 输入 id（项目）和 preview（冻结的预览），返回可选的运行标识。写入不自动重发，回执缺失需要刷新。 */
export async function applyTree(id: string, preview: TreePreview) {
  const body = { ...preview.request, token: preview.plan.token }
  const run = body.action === 'run'
  const result = await api<{ ok?: boolean; id?: string }>(base(id) + (run ? '/scripts/run' : '/git/worktrees'), {
    method: 'POST', body: JSON.stringify(run ? { worktree: body } : body), timeoutMs: 45000,
  })
  if (run ? !result.id : !result.ok) throw new Error('工作树操作回执不完整，请刷新后核对')
  return result.id
}
