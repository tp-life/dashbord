// 内容复用仅生成独立的目标草案。学习任务和版本不因复制获得任何原件读取权，确认前不写入仓储或同步。
import { createEdit, newStep } from './GoalStart'
import type { Goal } from './GoalsView'
import type { StudyRecord } from './researchModel'
import type { Course } from './CacheProject'
import type { Edition } from './library'

export type DraftGoal = (goal: Goal) => void

/** plan 接收标题、学科、验收条件和有序环节，返回一份未提交的学习目标。随机源不可用时由编辑器环境报告错误。 */
function plan(title: string, subject: string, criteria: string, labels: string[]): Goal {
  const goal = createEdit().goal
  const nodes: Goal['nodes'] = []
  // 保留顺序但重新分配节点身份。跨目标复用不应复制旧作答、完成状态或已签收的验收项。
  for (const label of labels) nodes.push(newStep(Array.from(label.trim()).slice(0, 120).join(''), nodes.at(-1)?.id))
  return { ...goal, title: Array.from(title).slice(0, 120).join(''), subject, criteria, nodes }
}

/** researchPlan 接收学习模块自主保存的研究记录，返回基于路径的独立草案。只沿用任务标题和符号，排除路径、仓库地址、源码和复述。 */
export function researchPlan(record: StudyRecord) {
  return plan(record.task.title, '源码研究', '闭卷复述关键调用路径与数据变化\n用一次独立验证说明静态分析与实际结果的差异', [
    '明确请求入口与可观察结果',
    ...record.task.steps.map((step, i) => '追踪第 ' + (i + 1) + ' 步 · ' + step.symbol),
    '合上源码独立还原路径', '验证关键分支并记录差异',
  ])
}

/** workshopPlan 接收缓存项目课程和练习模式字符串，返回覆盖各阶段的可编辑目标，不访问实验文件和运行结果。 */
export function workshopPlan(course: Course, mode: string) {
  return plan('缓存服务 · ' + mode + '实战', '项目实战', '逐阶段通过累计验收用例并完成评阅\n独立解释故障恢复、性能瓶颈与设计取舍',
    course.stages.map(s => s.title + ' · ' + s.goal))
}

/** projectPlan 接收只读项目任务的验收条件存在标志（boolean[]），返回不含任何项目原文的独立草案。大型项目按任务顺序分组以遵守两百步上限。 */
export function projectPlan(checks: boolean[]) {
  const labels = ['界定练习范围与独立验证环境']
  const size = Math.max(1, Math.ceil(checks.length / 198))
  for (let i = 0; i < checks.length; i += size) {
    const group = checks.slice(i, i + size)
    const range = group.length === 1 ? String(i + 1) : (i + 1) + '–' + (i + group.length)
    labels.push('任务 ' + range + (group.every(Boolean) ? ' · 设计并执行验收用例' : ' · 补充验收条件，准备边界用例'))
  }
  labels.push('复盘验证结果与尚未覆盖的风险')
  return plan('项目交付练习', '项目实战', '在隔离环境独立完成验证\n说明验收证据与尚未覆盖的情况', labels)
}

/** editionPlan 接收已选库版本，返回按单元拆分的学习草案。面试与设计另受权限控制，拒绝将其摘要转存至普通学习域。 */
export function editionPlan(edition: Edition): Goal {
  if (edition.kind === 'interview' || edition.kind === 'design' || edition.archived) throw new Error('该版本仅供原范围内复习')
  return plan(edition.content.title, '内容库学习', '独立复述每个单元的关键内容\n用一个新例子验证能否迁移应用',
    edition.content.units.map((unit, i) => '单元 ' + (i + 1) + ' · ' + unit.prompt))
}
