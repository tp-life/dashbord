/** 任务类型的本地展示协议。模板只辅助填写说明，切换分类不会改写工作流或用户已填写的内容。 */
export const taskTypes = {
  general: '通用', feature: '功能', bug: '缺陷', improvement: '改进',
  refactor: '重构', research: '调研', docs: '文档', ops: '运维',
} as const
export type TaskType = keyof typeof taskTypes

/** 说明沿用现有纯文本字段，未填写的模板不作为独立对象保存，也不向外部服务发送。 */
const prompts: Record<TaskType, string[]> = {
  general: [],
  feature: ['使用场景', '预期行为', '验收条件'],
  bug: ['复现步骤', '预期结果', '实际结果', '影响范围'],
  improvement: ['现状', '改进目标', '验收方式'],
  refactor: ['重构范围', '需保持的行为', '回归范围'],
  research: ['待解问题', '候选方案', '结论'],
  docs: ['目标读者', '覆盖内容', '核对方式'],
  ops: ['操作范围', '执行步骤', '验证与回退'],
}

/** 接收 kind（可选协议字符串），返回中文名称。旧记录默认通用，无法识别的值单独提示，无异常。 */
export function taskTypeLabel(kind?: string): string {
  if (!kind) return taskTypes.general
  return Object.hasOwn(taskTypes, kind) ? taskTypes[kind as TaskType] : '未知类型'
}

/** 接收 kind（任务类型）和 description（说明原文），返回追加缺失栏目后的文本，无异常。
 * 只识别行首的完整栏目名。保留原文空格和换行，反复插入同一模板不会复制已经填写的栏目。 */
export function appendTaskTemplate(kind: TaskType, description: string): string {
  if (!Object.hasOwn(prompts, kind)) return description
  const present = new Set(description.split(/\r?\n/).map(line => line.split(/[：:]/, 1)[0].trim()))
  const missing = prompts[kind].filter(label => !present.has(label))
  if (!missing.length) return description
  return description + (description ? '\n\n' : '') + missing.map(label => label + '：').join('\n\n')
}
