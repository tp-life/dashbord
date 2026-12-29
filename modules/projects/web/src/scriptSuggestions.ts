/** 本机服务通过宿主申请运行建议。只投影公开字段，脚本原稿、变量和执行历史始终由项目持有。 */
import type { scriptsApi } from './api'
import type { ProjectsFrontendCapabilities } from './contract'

type Suggestions = ProjectsFrontendCapabilities['projects.list_scripts.v1']

/**
 * 接收 load（脚本列表查询函数），返回宿主能力处理器。创建处理器时不执行网络请求。
 * 先验证来源，避免其他插槽用表单字段冒充本机服务。读取失败保留原错误供消费方降级。
 */
export function scriptSuggestions(load: typeof scriptsApi.list) {
  /** 接收 req（项目标识消息）和 meta（宿主调用信息），异步返回运行建议。无权、标识无效或查询失败时拒绝。 */
  return async function list(req: Suggestions['req'], meta: { callerId: string }): Promise<Suggestions['res']> {
    if (meta.callerId !== 'local') throw new Error('无权读取项目运行建议')
    if (!req.project_id?.trim()) throw new Error('缺少项目标识')
    const result = await load(req.project_id)
    const scripts: Suggestions['res']['scripts'] = []
    const run_targets: Suggestions['res']['run_targets'] = []
    for (const { id, source, name, dir, command, long, pinned, has_env } of result.scripts || []) {
      scripts.push({ id, source, name, dir, command, long, pinned, has_env })
    }
    for (const { label, build, command, dir, note } of result.run_targets || []) {
      run_targets.push({ label, build, command, dir, note })
    }
    return { scripts, run_targets }
  }
}
