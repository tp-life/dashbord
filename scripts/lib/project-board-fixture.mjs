/** Q69 万卡看板的数据分布。只经临时工作台的公开接口创建和回读，业务模块自行负责版本、事务和同步登记。 */
import { emptyWorkspace, request } from './project-sampling.mjs'

/** 接收 group（从零开始的整数项目序号），返回样本规模。越界拒绝生成，避免总规模无意漂移。 */
export function groupSize(group) {
  if (!Number.isInteger(group) || group < 0 || group >= 1000) throw new RangeError('项目序号越界')
  return group === 0 ? 10000 : group <= 90 ? 91 : 90
}

/** 接收 group（项目序号）和 number（项目内任务号），返回两版均支持的任务创建字段。编号越界时拒绝生成。 */
export function boardTaskFields(group, number) {
  if (!Number.isInteger(number) || number < 1 || number > groupSize(group)) throw new RangeError('任务序号越界')
  const ordinal = group * 10000 + number
  return {
    title: '任务 q69-' + ordinal, priority: number % 4, remind_minutes: -1,
    status: number % 10 === 0 ? 'done' : number % 5 === 0 ? 'doing' : 'todo',
  }
}

/** 接收 group（项目序号）、number（项目内任务号）、parent（当前项目父项标识）和 external（其他项目前置任务标识）。
 * 返回公开创建参数。任务号和外部归属缺失时抛错。使用固定操作号，保证重复建库的编号和相对位置可比较。 */
export function boardTask(group, number, parent, external) {
  const task = boardTaskFields(group, number)
  task.operation_id = '00000069-0002-4000-8000-' + String(group * 10000 + number).padStart(12, '0')
  // 父项、前置任务与拖动探针分离，避免完成确认或依赖门禁改变常规排序的测量含义。
  if (!group && number % 100 === 98) {
    if (!parent) throw new Error('样本缺少父任务')
    task.work = { parent_task_id: parent }
  }
  if (!group && number % 100 === 99) {
    if (!external) throw new Error('样本缺少跨项目前置任务')
    task.dependency_edit = { task_ids: [external], blocked: false, waiting: false }
  }
  return task
}

/** 接收 api（临时工作台请求函数），返回当前浏览器探针的最小定位范围和脱敏样本分布。
 * 先建外部项目前置任务，再写万卡看板。各项目按号串行，禁止重试后用不同顺序的样本补位。任何回执不一致均停止。 */
export async function prepareBoard(api) {
  const base = await emptyWorkspace(api)
  const projects = new Set()
  const tasks = new Set()
  let external
  let parent
  let project
  for (let index = 1; index <= 1000; index++) {
    const group = index % 1000
    const name = '看板样本 q69-' + String(group).padStart(4, '0')
    const row = await request(api, 'POST', base + 'empty', {
      name, operation_id: '00000069-0001-4000-8000-' + String(index).padStart(12, '0'),
    })
    if (!row.id || row.name !== name || projects.has(row.id)) throw new Error('看板项目样本重复或缺失')
    projects.add(row.id)
    if (!group) project = row.id
    const path = base + encodeURIComponent(row.id) + '/tasks'
    for (let n = 1; n <= groupSize(group); n++) {
      const input = boardTask(group, n, parent, external)
      const saved = await request(api, 'POST', path, input)
      if (!saved.id || tasks.has(saved.id) || saved.project_id !== row.id || saved.number !== n ||
          saved.title !== input.title || saved.status !== input.status) throw new Error('任务样本回执与预期不符')
      tasks.add(saved.id)
      if (group === 1 && n === 1) external = saved.id
      if (!group && n === 4) parent = saved.id
    }
  }
  const plan = await request(api, 'GET', base + encodeURIComponent(project) + '/plan')
  const columns = { todo: 0, doing: 0, done: 0 }
  let children = 0
  let dependencies = 0
  const seen = new Set()
  for (const task of plan.tasks) {
    if (!tasks.has(task.id) || task.project_id !== project || seen.has(task.id) ||
        !Object.hasOwn(columns, task.status) || task.column_id !== task.status) throw new Error('看板任务归属不符')
    seen.add(task.id)
    columns[task.status]++
    if (task.work?.parent_task_id === parent) children++
    if (task.work?.dependencies?.[external] % 2 === 1) dependencies++
  }
  if (tasks.size !== 100000 || columns.todo !== 8000 || columns.doing !== 1000 || columns.done !== 1000 ||
      children !== 100 || dependencies !== 100) throw new Error('看板样本分布不完整')
  const dataset = { seed: 'projects-board-v1', projects: projects.size, tasks: tasks.size, board: seen.size, columns, children, dependencies }
  return { scope: { project }, dataset }
}
