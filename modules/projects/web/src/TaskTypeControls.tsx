/** 看板、任务抽屉和拆解候选共用同一组类型选项。筛选中的空值表示不限类型，表单只能选择具体类型。 */
import { taskTypeLabel, taskTypes, type TaskType } from './taskTypes'

/** 无参数，返回八种类型的选项。顺序跟随协议展示表，不依赖浏览器语言，无异常。 */
export function TaskTypeOptions() {
  return <>{Object.entries(taskTypes).map(([key, label]) => <option key={key} value={key}>{label}</option>)}</>
}

/** 接收 value（类型或空字符串）及 onChange（筛选变更回调），返回可键盘操作的筛选框。请求错误由列表处理。 */
export function TaskTypeFilter({ value, onChange }: { value: TaskType | ''; onChange: (value: TaskType | '') => void }) {
  return <select aria-label="按任务类型筛选" className="ui-select h-10 w-auto text-[12.5px] sm:h-8"
    value={value} onChange={event => onChange(event.target.value as TaskType | '')}>
    <option value="">全部类型</option>
    <TaskTypeOptions />
  </select>
}

/** 接收 kind（可选任务类型），返回非通用任务的文字标记或空节点。旧任务保持简洁，未知类型不抛错。 */
export function TaskTypeBadge({ kind }: { kind?: TaskType }) {
  if (!kind || kind === 'general') return null
  return <span className="shrink-0 rounded-sm bg-tone-info-soft px-1.5 text-[11px] font-medium leading-[18px] text-tone-info">{taskTypeLabel(kind)}</span>
}
