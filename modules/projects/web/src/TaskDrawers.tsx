/** 全部任务和项目计划共用的抽屉。草稿只保留在当前页面，离开或撤权即释放，不写入偏好与备份。 */
import { useCallback, useLayoutEffect, useReducer, useRef } from 'react'
import type { Milestone, Task, TaskInput } from './api'
import type { DevelopmentFocus } from './taskDevelopmentRefs'
import { TaskDialog } from './PlanDialogs'
import { positionTop, restorePosition } from './restorePosition'
import { operationId } from './taskRequests'
import { changeSession, taskKey, taskReturnKey, type TaskSession } from './taskSessions'

/** 无参数，返回当前页面的编辑会话、打开入口、清理方法和列表容器。随机源不可用时沿用创建任务的错误处理。 */
export function useTaskEditors() {
  const [state, dispatch] = useReducer(changeSession, { kept: [] })
  const root = useRef<HTMLDivElement>(null)
  /** 接收 task（已存任务），无返回值。保留中的同目标由会话选择器还原，不能用最新版本覆盖未提交的表单。 */
  const open = useCallback((task: Task) => {
    dispatch({ type: 'open', target: { projectId: task.project_id, revision: operationId(), task } })
  }, [])
  /** 接收 projectId（项目标识）与 initial（快填结果），无返回值。新建和已存任务分别匹配，不按标题合并。 */
  function create(projectId: string, initial: Partial<TaskInput>) {
    dispatch({ type: 'open', target: { projectId, initial, revision: operationId() } })
  }
  /** 无参数、无返回值。权限撤销时销毁全部内存表单，旧回执失去目标。 */
  const clear = useCallback(() => dispatch({ type: 'reset' }), [])
  return { state, dispatch, root, open, create, clear }
}

type Editors = ReturnType<typeof useTaskEditors>
type Anchor = { source: TaskSession; order: string[]; index: number; top?: number }

/** 接收 root（当前页容器），返回本页任务键到可聚焦标题的映射。只读取本模块标记，避免动态选择器转义和同名冲突。 */
function taskButtons(root: HTMLElement) {
  const buttons = new Map<string, HTMLButtonElement>()
  for (const node of root.querySelectorAll<HTMLButtonElement>('button[data-task-return]')) {
    if (node.dataset.taskReturn && !node.disabled) buttons.set(node.dataset.taskReturn, node)
  }
  return buttons
}

/** 接收 editors（当前编辑状态和页面引用）及 rows（筛选后的有序任务），无返回值。只在切换实例时捕获顺序，重载不能抹去已删除项的邻居。 */
function useTaskReturn({ root, state: { current } }: Editors, rows: Task[]) {
  // 新快照只替换返回时的候选集合。保留打开时的完整顺序，避免虚拟段卸载后把相邻任务误判为已删除。
  const shown = useRef(rows)
  useLayoutEffect(() => { shown.current = rows }, [rows])
  const anchor = useRef<Anchor | undefined>(undefined)
  useLayoutEffect(() => {
    const page = root.current
    if (!page) return
    if (current) {
      const buttons = taskButtons(page)
      const order = page.querySelector('[data-task-board]') ? shown.current.map(taskKey) : [...buttons.keys()]
      const key = current.task && taskKey(current.task)
      const node = key ? buttons.get(key) : page.querySelector<HTMLButtonElement>('[data-task-detail]')
      anchor.current = { source: current, order, index: key ? order.indexOf(key) : -1, top: node ? positionTop(node) : undefined }
      return
    }
    const previous = anchor.current
    if (!previous) return
    // 等待内核释放抽屉焦点锁。已进入其他模态窗口时不抢焦点，立即重开或卸载则取消恢复。
    const frame = requestAnimationFrame(() => {
      anchor.current = undefined
      if (!page.isConnected || !page.getClientRects().length || document.querySelector('[aria-modal="true"]')) return
      const buttons = taskButtons(page)
      const board = page.querySelector('[data-task-board]')
      const key = taskReturnKey(previous.order, previous.index, new Set(board ? shown.current.map(taskKey) : buttons.keys()))
      if (board && key && previous.source.task) {
        board.dispatchEvent(new CustomEvent('projects:board-focus', { detail: { key, top: previous.top } }))
        return
      }
      const node = previous.source.task ? key && buttons.get(key) : page.querySelector<HTMLButtonElement>('[data-task-detail]')
      if (node) restorePosition(node, previous.top ?? positionTop(node))
      else (page.querySelector<HTMLElement>('[data-project-quick], [data-project-search] input') ?? page).focus()
    })
    return () => cancelAnimationFrame(frame)
  }, [current, root])
}

/** 接收 editors（页面会话）、rows（当前展示顺序）、name（项目名解析函数）、reload（刷新函数）和可选里程碑。
 * 返回保留的草稿入口及唯一可见抽屉。刷新错误由原页面展示，保存失败由对应的编辑器保留。 */
export function TaskDrawers({ editors, rows, name, reload, milestones, developmentFocus }: {
  developmentFocus?: DevelopmentFocus
  editors: Editors
  rows: Task[]
  name: (projectId: string) => string
  reload: () => Promise<void>
  milestones?: Milestone[]
}) {
  useTaskReturn(editors, rows)
  const { state: { current, kept, pending }, dispatch, open } = editors
  const task = current?.task
  const index = task ? rows.findIndex(row => row.id === task.id && row.project_id === task.project_id) : -1
  /** 接收 source（编辑会话），返回带项目名称的草稿说明。无项目名时仍可通过标识区分同号任务。 */
  function label(source: TaskSession) {
    const prefix = name(source.projectId) || source.projectId.slice(0, 8)
    return prefix + ' · ' + (source.task ? '任务 #' + source.task.number : '新任务')
  }

  return <>
    {!!kept.length && <div className="flex flex-wrap items-center gap-2 text-[12px] text-muted">
      暂存草稿，离开本页后丢失
      {kept.map(source => <button key={source.revision} type="button" className="ui-btn max-w-full"
        onClick={() => dispatch({ type: 'open', target: source })}>
        <span className="truncate">继续编辑 {label(source)}</span>
      </button>)}
    </div>}
    {[...kept, current].map(source => source && <TaskDialog
      key={source.revision} revision={source.revision} projectId={source.projectId} projectName={name(source.projectId)}
      developmentFocus={source === current ? developmentFocus : undefined}
      initial={source.initial} task={source.task} milestones={milestones} hidden={source !== current}
      versionChanged={source === current && index >= 0 && source.task?.updated_at !== rows[index].updated_at}
      onKeep={() => dispatch({ type: 'keep', source })}
      navigation={source === current && index >= 0 && !pending && rows.length > 1 && (
        <div className="flex items-center gap-2 text-[12px] text-muted">
          <button type="button" className="ui-btn ui-btn-sm" disabled={index === 0} onClick={() => open(rows[index - 1])}>上一项</button>
          <span>{index + 1} / {rows.length}</span>
          <button type="button" className="ui-btn ui-btn-sm" disabled={index + 1 === rows.length} onClick={() => open(rows[index + 1])}>下一项</button>
        </div>
      )}
      switching={pending && source === current ? { label: label(pending), cancel: () => dispatch({ type: 'cancel' }) } : undefined}
      onClose={() => dispatch({ type: 'close', source })} onSaved={reload}
    />)}
  </>
}
