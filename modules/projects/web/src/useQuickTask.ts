/** 看板和全部任务共用的快速输入。编辑时保留内存，主动提交才建立本机任务草稿，不进行后台重放。 */
import { useMemo, useRef, useState } from 'react'
import { parseQuick } from '@workbench/ui/datetime'
import { NO_REMINDER, type TaskInput } from './api'
import { useShell } from './runtime'
import { useTaskSubmission } from './TaskDrafts'
import type { TaskType } from './taskTypes'
import { operationId } from './taskRequests'

/**
 * 从 text（string）解析标题、日期与提醒，返回 TaskInput 或 null，不抛业务异常。
 * 每次编辑只解析一次，失败后重试时保持首次解析的相对日期。
 */
function toTask(text: string): TaskInput | null {
  const raw = text.trim()
  if (!raw) return null
  const q = parseQuick(raw)
  const dated = q && q.matched.length > 0 && q.title.trim() ? q : null
  return {
    title: dated?.title.trim() || raw, description: '', status: 'todo', priority: 0, milestone_id: '',
    due_at: dated?.start.toISOString() ?? null, all_day: dated?.allDay ?? true,
    remind_minutes: dated?.matched.some((m) => /提前|提醒/.test(m)) ? dated.remind : NO_REMINDER,
  }
}

/**
 * 按 projectId、milestoneId（string）绑定输入目标，onCreated 为成功后的刷新回调，taskType 为输入时选择的类型，iterationId 为可选的当前开放迭代。
 * 返回当前文本、解析结果、忙碌状态及编辑、提交方法。失败由宿主提示，不清空未确认输入。
 */
export function useQuickTask(projectId: string, milestoneId: string, onCreated: () => void, taskType: TaskType = 'general', iterationId?: string) {
  const { notify } = useShell()
  const saveTask = useTaskSubmission(onCreated)
  const [draft, setDraft] = useState({ text: '', operation: '', taskType })
  const [creating, setCreating] = useState(false)
  const pending = useRef(false)
  // 与操作号一起固定输入时的类型，切换筛选后重试不能把同一创建请求变成另一类任务。
  const parsed = useMemo(() => {
    const input = toTask(draft.text)
    return input ? { ...input, task_type: draft.taskType } : null
  }, [draft])
  /** text（string）为本次编辑，即使改回相同文本也保留新版本。无返回值，随机源异常向上传递。 */
  const edit = (text: string) => setDraft({ text, operation: operationId(), taskType })

  /** 无参数。返回 Promise<void>。重复回车不产生第二个请求，只有原草稿未再编辑时才清空。 */
  const submit = async () => {
    if (pending.current || !parsed || !projectId) return
    pending.current = true
    setCreating(true)
    try {
      const task = await saveTask(projectId, { ...parsed, iteration_id: iterationId, milestone_id: milestoneId }, draft.operation)
      setDraft((latest) => latest === draft ? { text: '', operation: '', taskType } : latest)
      notify('已添加任务 #' + task.number)
      onCreated()
    } catch (error) {
      notify(error instanceof Error ? error.message : '提交失败，输入已保留', true)
    } finally {
      pending.current = false
      setCreating(false)
    }
  }
  return { text: draft.text, edit, parsed, creating, submit }
}
