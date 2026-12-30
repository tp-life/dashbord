/** 本机检查只在当前对话框内保留运行依据。恢复时重新读取服务端结果，不缓存启动票据或成功授权。 */
import type { Script, ScriptRun } from './api'

export type CheckPurpose = NonNullable<ScriptRun['local_ci']>
export type CheckView = {
  project_id: string; purpose: CheckPurpose; history?: string
  script: Script; root: string; branch: string; head: string; target?: string; destination?: string
  files: number; digest: string; token?: string; run_id?: string
}

/** 接收 scripts（Script[]，服务端候选列表），返回能唯一定位的短脚本。结构异常或重复时抛错，不能猜测用户选择。 */
export function checkScripts(scripts: Script[]): Script[] {
  if (!Array.isArray(scripts)) throw new Error('本地检查列表无效')
  const seen = new Set<string>()
  for (const script of scripts) {
    if (typeof script?.id !== 'string' || !script.id || seen.has(script.id) || script.long !== false || script.has_env ||
        typeof script.command !== 'string' || !script.command.trim() || typeof script.dir !== 'string' || !script.dir) {
      throw new Error('本地检查脚本重复或不可用，请重新读取')
    }
    seen.add(script.id)
  }
  return scripts
}

/** 接收 view（CheckView）、project（项目号）、purpose（用途）、history（可选历史摘要）及 script（选中脚本）。
 * 仅当前项目和本次历史操作的预览可签发启动请求。命令被替换或上游缺失时返回假，不抛异常。 */
export function matchesCheckPreview(view: CheckView, project: string, purpose: CheckPurpose, history: string | undefined, script: Script): boolean {
  return typeof view?.token === 'string' && !!view.token.trim() && view.run_id === undefined &&
    view.project_id === project && view.purpose === purpose && view.history === history &&
    (purpose === 'commit' || purpose === 'amend' ? !!history : history === undefined) &&
    view.script?.id === script.id && view.script.command === script.command && view.script.dir === script.dir &&
    view.script.source === script.source && view.script.name === script.name && view.script.long === false && !view.script.has_env &&
    typeof view.root === 'string' && !!view.root && typeof view.branch === 'string' && typeof view.head === 'string' &&
    (view.head === '' || /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(view.head)) &&
    Number.isSafeInteger(view.files) && view.files >= 0 && typeof view.digest === 'string' && /^[0-9a-f]{64}$/.test(view.digest) &&
    (purpose !== 'push' || (!!view.head && typeof view.target === 'string' && !!view.target &&
      typeof view.destination === 'string' && !!view.destination))
}

/** 接收 run（ScriptRun）、view（批准的检查内容）和 id（可选原运行号）。返回进程与预览是否一致，无异常。
 * 脚本标识可在编辑后沿用，须同时验证目录与命令。取消或超时即使退出码为零也不能认作成功。 */
export function matchesCheckRun(run: ScriptRun, view: CheckView, id?: string): boolean {
  return typeof run?.id === 'string' && !!run.id.trim() && (id === undefined || run.id === id) &&
    run.project_id === view.project_id && run.local_ci === view.purpose && run.script_id === view.script.id &&
    run.command === view.script.command && run.dir === view.script.dir && !run.workflow &&
    ['running', 'success', 'error', 'cancelled'].includes(run.status) &&
    (run.status !== 'success' || (run.exit_code === 0 && !run.timed_out))
}

/** 接收 result（复核响应）、view（无启动票据的检查依据）和 run（原进程终态），返回是否可放行 Git 操作。
 * 窗口恢复也须匹配原工作树、输入和上游，任何字段缺失或错位都不能把另一份结果显示为已通过，无异常。 */
export function matchesCheckResult(result: CheckView, view: CheckView, run: ScriptRun): boolean {
  return run.status === 'success' && matchesCheckRun(run, view) && result?.run_id === run.id && result.token === undefined &&
    result.project_id === view.project_id && result.purpose === view.purpose && result.history === view.history &&
    result.script?.id === view.script.id && result.script.command === view.script.command && result.script.dir === view.script.dir &&
    result.script.source === view.script.source && result.script.name === view.script.name && result.script.long === false && !result.script.has_env &&
    result.root === view.root && result.branch === view.branch && result.head === view.head &&
    result.target === view.target && result.destination === view.destination && result.digest === view.digest && result.files === view.files
}
