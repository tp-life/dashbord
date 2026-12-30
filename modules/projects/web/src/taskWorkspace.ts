/** 任务工作区请求不进入本机草稿或跨端同步。所有写操作由用户逐次确认，不安排后台重试。 */
import type { AssistantSession } from './assistantSession'
import { api } from './runtime'

export type TaskTree = { path: string; branch: string; head: string }
export type TaskWorkspace = {
  base: { project_version: string; task_version: string; root: string; common: string; branch: string; head: string }
  branches: Record<string, string>
  trees: TaskTree[]
  // 版本仅用于本机目录比对。缺少版本的旧服务仍能展示清单，交接入口要求重新核对。
  handoff_session?: AssistantSession
  template_scope?: string
  tree_versions?: Record<string, string>
}
export type WorkspaceAction = { action: 'open'; tree: TaskTree; editor: string } |
  { action: 'branch' | 'worktree'; name: string; directory: string; start: string; start_head: string }

/** 由 project（项目标识）与 id（任务标识）生成模块内请求地址，返回字符串，无外部操作。 */
function endpoint(project: string, id: string) {
  return '/api/projects-hub/' + encodeURIComponent(project) + '/tasks/' + encodeURIComponent(id) + '/workspace'
}

/** 按 project（项目）、id（任务）、signal（取消信号）和 handoff（布尔值，是否核对手工交接范围）读取当前设备的工作区。返回快照，未绑定、超时或无权时拒绝。 */
export function readWorkspace(project: string, id: string, signal: AbortSignal, handoff = false) {
  return api<TaskWorkspace>(endpoint(project, id) + (handoff ? '?handoff=1' : ''), { cache: 'no-store', signal, timeoutMs: 32000 })
}

/** 接收项目与任务标识、用户看到的 ws（工作区快照）和 action（确认内容），返回完成通知。失败必须重新核对实际状态。 */
export async function runWorkspace(project: string, id: string, ws: TaskWorkspace, action: WorkspaceAction) {
  const reply = await api<{ ok: boolean }>(endpoint(project, id), {
    method: 'POST', body: JSON.stringify({ base: ws.base, ...action }), timeoutMs: 32000,
  })
  if (!reply.ok) throw new Error('未收到工作区回执，请重新读取')
}
