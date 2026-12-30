/** 项目计划与编辑会话。只有用户实际看到的已存计划项可以成为本机续办位置。 */
import { AIReviewButton, useAIInvalidation, type AIApproval } from './AIReview'
import { useResourceSuspension } from './useResourceVisibility'
import { memo, type DragEvent, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { ArrowUpRight, CalendarDays, CheckCircle2, ChevronDown, ChevronRight, Circle, Flag, FolderUp, GitCommitHorizontal, Loader2, Plus, Sparkles } from 'lucide-react'
import { useShell } from './runtime'
import { openLink } from './runtime'
import { Dialog } from './runtime'
import { Notice, SearchField } from './runtime'
import { fmtTime } from '@workbench/ui/datetime'
import { SlotPanels } from '@workbench/shell'
import { DeferredSection } from './DeferredSection'
import type { ProjectPanelPayload } from './contract'
import { isOverdue, NO_REMINDER, planApi, PRIORITY_LABEL, projectAiApi, taskInput, type Milestone, type Task, type TaskInput, type TaskStatus } from './api'
import { useHiddenFeatures } from './ProjectDisplaySettings'
import { useAIReady } from './AIDiagnoseBox'
import { MilestoneDialog } from './PlanDialogs'
import { PlanSubmission } from './TaskDrafts'
import { BoardSettings } from './BoardSettings'
import { boardRows, columnStatus, legacyColumns, reopenColumn, visibleColumn, type BoardColumn } from './boardColumns'
import { GateLabel, Prerequisites } from './TaskDependencies'
import { boardGap, moveOptions, positionForDrop, projectMove, type BoardProjection } from './taskPosition'
import { visibleChecks } from './TaskWorkFields'
import { planProgress, progressPercent } from './progressMetrics'
import { PlanProgress } from './PlanProgress'
import { PlanTimeline } from './PlanTimeline'
import { Iterations } from './Iterations'
import { Requirements } from './Requirements'
import type { Requirement } from './api'
import { activeDevelopment } from './taskDevelopmentRefs'
import { TaskDelivery } from './TaskDelivery'
import { TodayPlan } from './TodayPlan'
import { PlanRecycle } from './PlanRecycle'
import { taskTypeLabel, type TaskType } from './taskTypes'
import { TaskTypeBadge, TaskTypeFilter, TaskTypeOptions } from './TaskTypeControls'
import { quickTaskEnter } from './projectShortcuts'
import { useQuickTask } from './useQuickTask'
import { acceptCandidates, candidate, type Candidate } from './taskRequests'
import { taskKey } from './taskSessions'
import { TaskWindows, useBoardFocus } from './TaskWindow'
import { developmentEventKey, type DevelopmentFocus } from './taskDevelopmentRefs'
import { planReference } from './projectVisits'
import { TaskDrawers, useTaskEditors } from './TaskDrawers'
import { useTaskSnapshot } from './useTaskSnapshot'
import { projectColor } from './visual'

/** 看板三列沿用主题色，文字状态同时保留，避免单靠颜色辨识。 */
const COLUMN_STYLE: Record<TaskStatus, { edge: string; dot: string; count: string }> = {
  todo: { edge: 'border-t-tone-info-bright', dot: 'bg-tone-info-bright', count: 'bg-tone-info-soft text-tone-info' },
  doing: { edge: 'border-t-tone-warn-bright', dot: 'bg-tone-warn-bright', count: 'bg-tone-warn-soft text-tone-warn' },
  done: { edge: 'border-t-tone-ok-bright', dot: 'bg-tone-ok-bright', count: 'bg-tone-ok-soft text-tone-ok' },
}

const ALL = '*'
const NONE = '-'

/** 计划加载后按序号消费一次的任务或里程碑定位请求。 */
export interface PlanFocus {
  ref: string
  seq: number
}

/**
 * 按 projectId（string）、可选面板和提醒定位参数展示看板，返回 React 元素。
 * 项目变化时重建加载和编辑状态，加载失败保留上次成功结果供用户重试。
 */
export function PlanTab({
  projectId,
  panel,
  focus,
  onConsumeFocus,
  onVisit,
}: {
  projectId: string
  /** 项目详情提供给插槽的公开上下文，独立看板可以省略。 */
  panel?: ProjectPanelPayload
  focus?: PlanFocus | null
  onConsumeFocus?: (seq: number) => void
  onVisit?: (tab: 'plan', ref: string) => void
}) {
  const { notify } = useShell()
  const [msFilter, setMsFilter] = useState<string>(ALL)
  const editors = useTaskEditors()
  const { open } = editors
  const [developmentFocus, setDevelopmentFocus] = useState<DevelopmentFocus>()
  const [msDlg, setMsDlg] = useState<{ milestone?: Milestone } | null>(null)
  const [searchQ, setSearchQ] = useState('')
  const [typeFilter, setTypeFilter] = useState<TaskType | ''>('')
  const [iterationFilter, setIterationFilter] = useState('')
  const [prioFilter, setPrioFilter] = useState(-1)
  const [decomposeOpen, setDecomposeOpen] = useState<Requirement | boolean>(false)
  /** 接收本轮取消信号，返回当前项目计划。项目归属不一致时拒绝将其他项目任务交给抽屉。 */
  const read = useCallback(async (signal: AbortSignal) => {
    const result = await planApi.get(projectId, signal)
    if (result.iterations?.some(row => row.project_id !== projectId) || result.requirements?.some(row => row.project_id !== projectId) || result.tasks.some(t => t.project_id !== projectId) || result.milestones.some(m => m.project_id !== projectId)) {
      throw new Error('计划归属与当前项目不符，请重新读取')
    }
    // 过滤前解析名称，避免父项位于其他里程碑时误报丢失。离线出现跨层或环时只提示核对。
    const iterations = new Map(result.iterations?.map(row => [row.id, row.title]))
    const byId = new Map(result.tasks.map(row => [row.id, row]))
    for (const row of result.tasks) {
      if (row.work?.iteration_id) row.iteration_label = iterations.get(row.work.iteration_id) ?? '原迭代待核对'
      const parent = row.work?.parent_task_id && byId.get(row.work.parent_task_id)
      if (parent && !parent.work?.parent_task_id && !row.parent_unavailable) row.parent_label = `#${parent.number} · ${parent.title}`
    }
    return result
  }, [projectId])
  const { clear } = editors
  /** 无参数和返回值。撤权后所有编辑快照一并失效，重新获取权限也不能自动打开旧的里程碑。 */
  const clearPlan = useCallback(() => {
    clear()
    setMsDlg(null)
    setDevelopmentFocus(undefined)
    setDecomposeOpen(false)
  }, [clear])
  const { data: plan, error, load } = useTaskSnapshot(read, clearPlan, true)
  const hidden = useHiddenFeatures()
  const aiReady = useAIReady()

  // 同步后已删除的里程碑没有筛选入口，只在取得完整计划后重置失效的条件。
  useEffect(() => {
    if (plan) setIterationFilter(current => current === 'unplanned' || plan.iterations?.some(row => row.id === current) ? current : '')
    if (plan) setMsFilter(current => current === ALL || current === NONE || plan.milestones.some(m => m.id === current) ? current : ALL)
  }, [plan])

  // 以实际显示的编辑器为准。待确认切换、后台重载、隐藏的草稿和未保存的新任务都没有新的访问记录。
  const taskId = editors.state.current?.task?.id
  const milestoneId = msDlg?.milestone?.id
  useEffect(() => {
    if (milestoneId) onVisit?.('plan', 'milestone:' + milestoneId)
    else if (taskId) onVisit?.('plan', 'task:' + taskId)
  }, [taskId, milestoneId, onVisit])

  // 切换确认期间仍由旧抽屉保存输入。取消切换、关闭或暂存后丢弃定位，不让下次手动打开时抢走焦点。
  const pendingId = editors.state.pending?.task?.id
  useEffect(() => {
    if (developmentFocus && developmentFocus.task !== taskId && developmentFocus.task !== pendingId) setDevelopmentFocus(undefined)
  }, [developmentFocus, taskId, pendingId])

  // 保留草稿的任务快照不会随后台刷新而换掉。当前关联若已被解除或替换，只撤下高亮，绝不重建用户表单。
  const located = useMemo(() => {
    if (!developmentFocus || taskId !== developmentFocus.task) return
    const current = plan?.tasks.find(row => row.id === taskId)?.work?.development?.[developmentFocus.key]
    const editing = editors.state.current?.task?.work?.development?.[developmentFocus.key]
    return current?.value && current.value === editing?.value && current.version === developmentFocus.version
      ? developmentFocus : { ...developmentFocus, version: 0 }
  }, [plan, taskId, developmentFocus, editors.state.current])

  // 深链须在当前项目的计划内重新定位，避免恢复时按编号或名称误开其他任务。
  const handled = useRef(0)
  useEffect(() => {
    if (!plan || !focus || handled.current === focus.seq) return
    handled.current = focus.seq
    onConsumeFocus?.(focus.seq)
    const [kind, id] = focus.ref.split(':')
    // 只有任务允许附带经核对的研发关联。其余计划对象必须完整匹配，不能把多段旧地址截成另一条有效记录。
    if (kind !== 'task' && !planReference(focus.ref)) {
      notify('计划定位标识无效，请重新选择', true)
      return
    }
    if (kind === 'task') {
      const t = plan.tasks.find((x) => x.id === id)
      if (!t) {
        notify('任务不存在或已删除', true)
        return
      }
      const key = developmentEventKey(focus.ref.slice(5), t.id)
      if (focus.ref !== 'task:' + t.id && !key) {
        notify('任务关联标识无效，请重新检索', true)
        return
      }
      // 任务可以独立打开。关联在检索后被解除时保留当前任务，明确提示引用失效，不搜索同名替代项。
      const version = t.work?.development?.[key]?.version ?? 0
      setDevelopmentFocus(key ? { task: t.id, key, version, seq: focus.seq } : undefined)
      open(t)
    } else if (kind === 'requirement') {
      // 交给需求区按本次加载的可见行展开。失效链接只提示，不能打开新建或编辑窗口。
      if (!plan.requirements?.some(row => row.id === id)) notify('需求不存在或已回收', true)
    } else if (kind === 'milestone') {
      const m = plan.milestones.find((x) => x.id === id)
      if (m) setMsDlg({ milestone: m })
      else notify('里程碑不存在或已删除', true)
    }
  }, [plan, focus, notify, onConsumeFocus, open])

  const tasks = useMemo(() => {
    const all = plan?.tasks || []
    const kw = searchQ.trim().toLowerCase()
    return all.filter((t) => {
      if (iterationFilter === 'unplanned' ? !!t.work?.iteration_id : iterationFilter && t.work?.iteration_id !== iterationFilter) return false
      if (msFilter === NONE && t.milestone_id) return false
      if (msFilter !== ALL && msFilter !== NONE && t.milestone_id !== msFilter) return false
      if (typeFilter && (t.task_type ?? 'general') !== typeFilter) return false
      if (prioFilter >= 0 && t.priority !== prioFilter) return false
      if (kw && !t.title.toLowerCase().includes(kw) && !t.description.toLowerCase().includes(kw) && !`#${t.number}`.includes(kw)) return false
      return true
    })
  }, [plan, msFilter, iterationFilter, prioFilter, typeFilter, searchQ])

  const activeIteration = plan?.iterations?.find(row => row.id === iterationFilter && !row.ending)
  const layout = plan?.columns ?? legacyColumns
  const columns = useMemo(() => boardRows(layout, tasks), [layout, tasks])
  // 抽屉和看板使用完全相同的列顺序与卡片位置，筛选不影响实际归属。
  const ordered = useMemo(() => layout.flatMap(col => columns[col.id]), [columns, layout])

  // 里程碑按本轮快照建索引，避免每次拖动让每张卡片重新线性查找。
  const milestoneTitles = useMemo(() => new Map(plan?.milestones.map(row => [row.id, row.title])), [plan])
  /** 接收 id（里程碑标识），返回当前名称。已删除或无权限时不展示旧标题，无异常。 */
  const msName = useCallback((id: string) => milestoneTitles.get(id), [milestoneTitles])
  const failure = error && <Notice tone="error">{error} <button type="button" className="ui-btn" onClick={load}>重试</button></Notice>
  if (error && !plan) return failure
  if (!plan) return <div className="text-[13px] text-muted">加载中…</div>

  const milestones = plan.milestones

  return (
    <div className="space-y-5" ref={editors.root} tabIndex={-1}>
      {failure}
      <TaskDrawers editors={editors} rows={ordered}
        developmentFocus={located} name={() => panel?.projectName ?? ''} reload={load} milestones={milestones} />
      {/* 详情页已按项目标识重建整个计划。工具栏和下方各区使用自己的固定位置，
          避免同级组件重复使用项目键，导致条件项变化时残留旧按钮、重复面板并推走焦点。 */}
      <div className="flex flex-wrap items-center gap-2">
        <div className="min-w-0 flex-1 basis-64">
          <QuickTask
            iterationId={activeIteration?.id}
            taskType={typeFilter || 'general'}
            projectId={projectId}
            milestoneId={msFilter !== ALL && msFilter !== NONE ? msFilter : ''}
            onCreated={load}
            onDetail={initial => editors.create(projectId, { task_type: typeFilter || 'general', ...initial, iteration_id: activeIteration?.id, milestone_id: msFilter !== ALL && msFilter !== NONE ? msFilter : '' })}
          />
        </div>
        {plan.columns && <BoardSettings project={projectId} layout={layout} reload={load} />}
        <PlanRecycle projectId={projectId} onChanged={load} />
        {aiReady && !hidden.has('assist') && (
          <button type="button" className="ui-btn h-9 shrink-0" onClick={() => setDecomposeOpen(true)} title="输入需求描述，用 AI 自动拆解为多个任务卡片">
            <Sparkles className="h-3.5 w-3.5 text-primary" /> AI 拆解需求
          </button>
        )}
      </div>

      {plan.requirements && <Requirements project={projectId} rows={plan.requirements} tasks={plan.tasks}
        focus={focus?.ref.startsWith('requirement:') ? focus : null} reload={load} split={setDecomposeOpen} />}
      {plan.iterations && <Iterations project={projectId} rows={plan.iterations} tasks={plan.tasks}
        reload={load} filter={iterationFilter} select={setIterationFilter} />}
      <PlanTimeline project={projectId} reload={load} />
      <MilestoneStrip milestones={milestones} tasks={plan.tasks} active={msFilter} onFilter={setMsFilter} onEdit={(m) => setMsDlg({ milestone: m })} onAdd={() => setMsDlg({})} />

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <TaskTypeFilter value={typeFilter} onChange={setTypeFilter} />
          <select aria-label="筛选任务优先级" className="ui-select h-8 w-auto text-[12px]" value={prioFilter} onChange={(e) => setPrioFilter(Number(e.target.value))}>
            <option value={-1}>全部优先级</option>
            <option value={3}>高优先</option>
            <option value={2}>中优先</option>
            <option value={1}>低优先</option>
            <option value={0}>无优先级</option>
          </select>
        </div>
        <div data-project-search className="contents"><SearchField value={searchQ} onChange={setSearchQ} placeholder="搜索看板任务或 #编号" /></div>
      </div>

      <PlanProgress tasks={tasks} milestones={msFilter === ALL ? milestones : milestones.filter(m => m.id === msFilter)} />
      <Board
        key={JSON.stringify([projectId, layout])}
        layout={layout}
        projectId={projectId}
        msName={msName}
        columns={columns}
        onOpen={open}
        onQuickStatus={async (t, next) => {
          // 快捷按钮没有例外授权，用户需要看到完整清单后在编辑器里确认。
          if (next === 'done' && (visibleChecks(t.work).some(([, item]) => !item.done) ||
            plan.tasks.some(child => child.work?.parent_task_id === t.id && child.status !== 'done'))) {
            notify('请在详情中核对未完事项，然后选择完成', true)
            open(t)
            return
          }
          try {
            await planApi.updateTask(t.id, { ...taskInput(t), status: next }, t)
            load()
          } catch (e: any) {
            notify(e.message, true)
          }
        }}
        onMoved={load}
      />

      {/* 外部贡献区独立处理焦点，项目单键不能接管其控件。 */}
      {panel && !hidden.has('extensions') && <DeferredSection>
        <div className="contents" data-project-key-scope="external"><SlotPanels slot="projects.plan.sections" payload={panel} /></div>
      </DeferredSection>}

      {msDlg && <MilestoneDialog key={JSON.stringify([projectId, msDlg.milestone?.id])} projectId={projectId} milestone={msDlg.milestone} onClose={() => setMsDlg(null)} onSaved={load} />}
      {decomposeOpen && (
        <AIDecomposeDialog
          projectId={projectId}
          projectName={panel?.projectName || projectId}
          source={typeof decomposeOpen === 'object' ? decomposeOpen : undefined}
          allowAI={!!aiReady && !hidden.has('assist')}
          iteration={activeIteration}
          existing={plan.tasks}
          refresh={load}
          milestones={milestones}
          defaultType={typeFilter || 'general'}
          defaultMilestoneId={msFilter !== ALL && msFilter !== NONE ? msFilter : ''}
          onClose={() => setDecomposeOpen(false)}
          onCreated={() => {
            setDecomposeOpen(false)
            load()
          }}
        />
      )}
    </div>
  )
}

/**
 * 展示单行快速输入。参数为项目与里程碑 ID（string）、类型（TaskType）、刷新和详细编辑回调。
 * 返回 React 元素，创建失败时保留输入并由宿主提示。
 */
function QuickTask({ projectId, milestoneId, iterationId, taskType, onCreated, onDetail }: {
  iterationId?: string
  taskType: TaskType
  projectId: string
  milestoneId: string
  onCreated: () => void
  onDetail: (t: Partial<TaskInput>) => void
}) {
  const { text, edit, parsed, creating, submit } = useQuickTask(projectId, milestoneId, onCreated, taskType, iterationId)
  return (
    <div>
      <div className="flex gap-2">
        <input
          className="ui-input min-h-10 min-w-0 flex-1"
          aria-label="快速添加任务"
          data-project-quick={projectId}
          value={text}
          onChange={(e) => edit(e.target.value)}
          onKeyDown={(e) => quickTaskEnter(e.nativeEvent) && submit()}
          placeholder="添加任务，例如：周五 完成登录页 / 明天 15:00 联调接口 提前30分钟"
        />
        <button type="button" className="ui-btn shrink-0" data-task-detail disabled={creating} onClick={() => onDetail(parsed || { title: text })}>
          <Plus className="h-3.5 w-3.5" /> 详细
        </button>
      </div>
      {parsed && text.trim() && (
        <div className="mt-1.5 flex flex-wrap items-center gap-2 pl-1 text-[12px] text-muted">
          <span>{taskTypeLabel(parsed.task_type)}</span>
          <span className="min-w-0 break-all text-ink">{parsed.title}</span>
          {parsed.due_at && (
            <span className="inline-flex items-center gap-1">
              <CalendarDays className="h-3 w-3" />
              {dueLabel(parsed.due_at, parsed.all_day)}
              {parsed.remind_minutes >= 0 && ` · 提醒`}
            </span>
          )}
          {/* 触控设备没有可靠的回车提交键，按钮和回车共用同一草稿身份与防重入口。 */}
          <button type="button" className="ui-btn ui-btn-primary ml-auto min-h-10" disabled={creating} onClick={() => void submit()}>
            {creating ? '提交中…' : '添加任务'}
          </button>
        </div>
      )}
    </div>
  )
}

/** 接收 iso（截止时间）和 allDay（全天标记），返回按本地自然日显示的标签。调用方已排除未定日期。 */
export function dueLabel(iso: string, allDay: boolean): string {
  const d = new Date(iso)
  const today = new Date()
  today.setHours(0, 0, 0, 0)
  const days = Math.round((new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime() - today.getTime()) / 86400000)
  const day = days === 0 ? '今天' : days === 1 ? '明天' : days === -1 ? '昨天' : `${d.getMonth() + 1}月${d.getDate()}日`
  return allDay ? day : `${day} ${fmtTime(d)}`
}

/** 接收里程碑、任务数组、筛选标识和增改回调，返回可选分组与计数；空集合仍提供未分配入口。 */
function MilestoneStrip({
  milestones,
  tasks,
  active,
  onFilter,
  onEdit,
  onAdd,
}: {
  milestones: Milestone[]
  tasks: Task[]
  active: string
  onFilter: (id: string) => void
  onEdit: (m: Milestone) => void
  onAdd: () => void
}) {
  // 目标卡片固定展示全项目贡献，筛选后的件数和权重另在当前范围摘要中呈现。
  const progress = useMemo(() => planProgress(tasks, milestones), [tasks, milestones])
  // 筛选按钮显示可打开的全部卡片数，包含父项和取消项。单次遍历建立索引，避免每个目标各扫一次完整项目。
  const counts = useMemo(() => {
    const index = new Map<string, number>()
    for (const task of tasks) {
      const id = task.milestone_id || ''
      index.set(id, (index.get(id) ?? 0) + 1)
    }
    return index
  }, [tasks])
  /** 接收标识与名称、数量、可选颜色，返回筛选按钮。只切换当前页状态，不修改任务归属。 */
  const chip = (id: string, label: string, count: number, color?: { bg: string; fg: string }) => (
    <button
      key={id}
      type="button"
      onClick={() => onFilter(id)}
      className={`inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-[12.5px] ${active === id ? (color ? 'font-medium' : 'border-ink bg-ink text-canvas') : 'border-hairline text-muted hover:text-ink'}`}
      style={active === id && color ? { background: color.bg, color: color.fg, borderColor: color.fg } : undefined}
    >
      {color && <span className="h-2 w-2 rounded-full" style={{ background: color.fg }} />}
      {label} <span className="font-mono text-[11px] opacity-70">{count}</span>
    </button>
  )
  return (
    <div className="space-y-3">
      {milestones.length > 0 && (
        <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
          {milestones.map((m) => {
            const { finished, total, weight } = progress.goals.get(m.id)!
            const pct = total ? finished * 100 / total : 0
            const late = !m.done && m.due_at && new Date(m.due_at).getTime() + 86400000 <= Date.now()
            const c = projectColor(m.id)
            return (
              <button
                key={m.id}
                type="button"
                onClick={() => onEdit(m)}
                className={`ui-card ui-card-link border-t-[3px] p-3.5 text-left ${late ? '!border-tone-error-bright/70' : ''}`}
                style={{ borderTopColor: m.done ? 'var(--color-tone-ok-bright)' : late ? 'var(--color-tone-error-bright)' : c.fg }}
              >
                <div className="flex items-center gap-2">
                  <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-md" style={{ background: m.done ? 'var(--color-tone-ok-soft)' : late ? 'var(--color-tone-error-soft)' : c.bg }}>
                    <Flag className="h-3.5 w-3.5" style={{ color: m.done ? 'var(--color-tone-ok-bright)' : late ? 'var(--color-tone-error-bright)' : c.fg }} />
                  </span>
                  <span className={`truncate text-[13.5px] font-medium ${m.done ? 'text-muted line-through' : 'text-ink'}`}>{m.title}</span>
                  <span className={`ml-auto shrink-0 rounded-full px-2 text-[12px] leading-5 ${late ? 'bg-tone-error-soft font-medium text-tone-error' : m.done ? 'bg-tone-ok-soft text-tone-ok' : 'text-muted'}`}>
                    {m.done ? '已验收' : m.due_at ? dueLabel(m.due_at, true) + (late ? ' · 逾期' : '') : '未定日期'}
                  </span>
                </div>
                <div className="mt-2.5 h-1.5 overflow-hidden rounded-full bg-surface-sunken">
                  <div
                    className="h-full rounded-full"
                    style={{ width: `${pct}%`, background: pct === 100 ? 'var(--color-tone-ok-bright)' : late ? 'var(--color-tone-error-bright)' : c.fg }}
                  />
                </div>
                <div className="mt-1.5 flex text-[11.5px] text-muted">
                  {total ? finished + '/' + total + ' 项完成' : '无有效项'} · 权重 {weight}
                  <span className="ml-auto font-mono font-medium" style={{ color: pct === 100 ? 'var(--color-tone-ok)' : c.fg }}>
                    {progressPercent(finished, total) ?? '暂无任务'}
                  </span>
                </div>
              </button>
            )
          })}
        </div>
      )}
      <div className="flex flex-wrap items-center gap-2">
        {chip(ALL, '全部', tasks.length)}
        {milestones.map((m) => chip(m.id, m.title, counts.get(m.id) ?? 0, projectColor(m.id)))}
        {milestones.length > 0 && chip(NONE, '未分配', counts.get('') ?? 0)}
        <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]" onClick={onAdd}>
          <Flag className="h-3.5 w-3.5" /> 新建里程碑
        </button>
      </div>
    </div>
  )
}

/**
 * 根据项目 ID、可见任务、里程碑名称和编辑、刷新回调渲染看板，返回 React 元素。
 * 拖动失败时保留目标提示并刷新最新快照，避免用本地推算的次序覆盖隐藏项。
 */
function Board({
  layout, columns,
  projectId,
  msName,
  onOpen,
  onQuickStatus,
  onMoved,
}: {
  layout: BoardColumn[]
  columns: Record<string, Task[]>
  projectId: string
  msName: (id: string) => string | undefined
  onOpen: (t: Task) => void
  onQuickStatus: (t: Task, next: TaskStatus) => void
  onMoved: () => Promise<void>
}) {
  const { notify } = useShell()
  const { move } = useContext(PlanSubmission)
  const [drag, setDrag] = useState<{ card: Task; base: typeof columns }>()
  const activeDrag = drag?.base === columns ? drag.card : undefined
  const marker = useRef<HTMLElement | null>(null)
  const [saving, setSaving] = useState(false)
  const [projection, setProjection] = useState<BoardProjection & { dragged: boolean }>()
  const dropTarget = useRef<HTMLDivElement>(null)
  // 只在生成意图的原始筛选快照上展示临时位置。新快照可能来自同步、撤权或其他编辑，不允许迟到回执覆盖它。
  const pending = projection?.base === columns ? projection : undefined
  const displayed = pending?.rows ?? columns
  const { root, focusKey, followMove } = useBoardFocus(layout, displayed, saving)
  const [intent, setIntent] = useState('')
  // 打开移动面板时冻结可见顺序和任务版本。同一时刻只允许一次位置提交，不能在同步刷新后按新下标猜测原意。
  const [choosing, setChoosing] = useState<{ task: Task; columns: Record<string, Task[]> }>()
  const moving = useRef(false)

  /** 无参数和返回值。只在鼠标放置后的首次布局核对落点，不等待网络，也不改变焦点。
   * 拖到长列末尾时，虚拟段重新测高和新增的确认提示可能把卡片挤出窗口。
   * 已在视口内、已换快照或页面不可见时不滚动。菜单移动仍由原有的回执后焦点恢复处理。 */
  useLayoutEffect(() => {
    const target = dropTarget.current
    if (!pending?.dragged || !target || document.hidden) return
    const rect = target.getBoundingClientRect()
    if (rect.height && (rect.top < 0 || rect.bottom > window.innerHeight)) {
      // 留出提示消失和相邻段测高的空间。贴边对齐会因子像素取整而再次裁切卡片。
      target.scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' })
    }
  }, [pending])

  /** 接收 task（拖起时的任务），无返回值。冻结原始快照引用，刷新后任何旧间隙均不得重用。 */
  const startDrag = useCallback((task: Task) => {
    if (!moving.current) setDrag({ card: task, base: columns })
  }, [columns])
  /** 接收 task（待移动任务），无返回值。保留触控用户最初看到的目标顺序以便生成相对位置。 */
  const choose = useCallback((task: Task) => setChoosing({ task, columns }), [columns])
  /** 无参数和返回值。仅清理本板放置线，不更新任何任务状态，已卸载节点也可安全清理。 */
  const clearMarker = useCallback(() => {
    if (marker.current) delete marker.current.dataset.drop
    marker.current = null
  }, [])
  /** 无参数和返回值。取消拖动及本机提示，浏览器重复发送结束事件时可安全重入。 */
  const endDrag = useCallback(() => {
    clearMarker()
    setDrag(undefined)
  }, [clearMarker])
  // 新快照可能连原目标列都已删除。绘制前撤掉旧菜单，防止将旧下标套在另一列或访问不存在的列。
  const menu = choosing?.columns === columns ? choosing : undefined
  useLayoutEffect(() => {
    if ((drag && !activeDrag) || (choosing && !menu)) {
      endDrag()
      setChoosing(undefined)
      setIntent('看板已更新，请重新选择移动位置。')
    }
  }, [drag, activeDrag, choosing, menu, endDrag])

  // 只在拖动时监听祖先的原生滚动，删除过时指示线。下一次悬停和松手都重新命中，不主动滚动宿主页面。
  useLayoutEffect(() => {
    if (!activeDrag) return
    window.addEventListener('scroll', clearMarker, true)
    window.addEventListener('resize', clearMarker)
    return () => {
      window.removeEventListener('scroll', clearMarker, true)
      window.removeEventListener('resize', clearMarker)
    }
  }, [activeDrag, clearMarker])
  useResourceSuspension(() => {
    if (!drag && !choosing) return
    endDrag()
    setChoosing(undefined)
    setIntent('窗口已变化，请重新核对移动位置。')
  })

  /** 接收 event（列上的 DragEvent）与 length（可见任务数），返回原始可见列的间隙下标。
   * 列头和列尾有独立放置区。侧边、未挂载的虚拟段和脱离当前列的节点不代表列尾，返回空值并撤掉提示线。 */
  function locateGap(event: DragEvent<HTMLDivElement>, length: number) {
    const selector = '[data-board-index], [data-board-edge]'
    const zone = event.target instanceof Element ? event.target.closest<HTMLElement>(selector) : null
    // 释放时再次命中最上层元素。原生边缘滚动可能已换段，弹层或固定工具栏也可能挡住先前的目标。
    if (!zone || !event.currentTarget.contains(zone) || document.hidden ||
        (event.type === 'drop' && document.elementFromPoint(event.clientX, event.clientY)?.closest(selector) !== zone)) {
      clearMarker()
      return
    }
    const hit = boardGap(event, zone.getBoundingClientRect(), {
      boardEdge: zone.dataset.boardEdge, boardIndex: zone.dataset.boardIndex,
    }, length)
    if (!hit) {
      clearMarker()
      return
    }
    const { gap, side } = hit
    // 指示线仅改变伪元素，不挤动列表，也不需在每个拖动事件里重绘整板。
    if (marker.current !== zone) {
      clearMarker()
      marker.current = zone
    }
    if (zone.dataset.drop !== side) zone.dataset.drop = side
    return gap
  }

  /** 接收原卡片、目标列、可见间隙、当时的列快照及可选的本次越过原因，返回提交 Promise。拖放和键盘菜单共享版本与锚点校验，冲突不自动重试。 */
  const drop = async (card: Task | null, col: string, index: number, visible: Task[], reason?: string) => {
    endDrag()
    if (!card || moving.current || document.hidden || visible !== columns[col]) return
    setChoosing(undefined)
    const destination = layout.find(c => c.id === col)
    if (!destination) return
    const source = visibleColumn(layout, card)
    const position = positionForDrop(card, source.id === col ? card.status : columnStatus(destination), visible, index, {
      from_column: source.id, to_column: destination.id,
    })
    if (!position) return
    const preview = projectMove(columns, projectId, position)
    if (!preview) {
      setIntent('任务或目标位置已变化，请按最新看板重新选择。')
      return
    }
    const anchor = visible.find(t => t.id === position.anchor_id)
    const place = anchor ? ' #' + anchor.number + (position.after ? ' 之后' : ' 之前') : '列尾'
    const target = destination.name + place
    moving.current = true
    // 菜单关闭时触发按钮可能随跨列移动卸载。只为显式菜单操作保留原任务键，拖放不改变键盘焦点。
    if (choosing?.task === card) followMove(taskKey(card))
    setProjection({ ...preview, dragged: choosing?.task !== card })
    setSaving(true)
    setIntent('正在将任务 #' + card.number + ' 移至' + target)
    let submitted = false
    try {
      await move(projectId, { ...position, override_reason: reason }, card, anchor, { from_name: visibleColumn(layout, card).name, to_name: destination.name })
      submitted = true
      setIntent('任务 #' + card.number + ' 的移动已提交，正在核对' + target)
    } catch (error) {
      // 包括失联和已保存的离线草稿。先撤下临时位置，不等待下一次网络请求，绝不按本地顺序发起补偿写入。
      setProjection(undefined)
      setIntent('请核对任务 #' + card.number + ' 的目标位置（' + target + '），确认最新顺序后再操作。')
      notify(error instanceof Error ? error.message : '任务位置未确认', true)
    } finally {
      try {
        await onMoved()
      } finally {
        moving.current = false
        setProjection(undefined)
        setSaving(false)
        if (submitted) setIntent('任务 #' + card.number + ' 的移动已提交至' + target + '，实际位置以最新读取为准。')
      }
    }
  }

  return (
    <>
      <p role="status" aria-live="polite" aria-atomic="true" className="text-[13px] text-muted empty:sr-only">{intent}</p>
      {menu && <MoveTask layout={layout} task={menu.task} columns={menu.columns} close={() => setChoosing(undefined)}
        confirm={(col, gap, reason) => void drop(menu.task, col, gap, menu.columns[col], reason)} />}
      {/* 单列轨道允许缩到内容最小宽度以下，长英文标题在卡内换行。桌面仍按列数水平滚动。 */}
      <div ref={root} data-task-board aria-busy={saving}
        className="grid grid-cols-1 gap-4 lg:grid-cols-none lg:grid-flow-col lg:auto-cols-[minmax(16rem,1fr)] lg:overflow-x-auto lg:pb-3">
        {layout.map(column => {
          const col = column.id
          const status = columnStatus(column)
          const rows = displayed[col]
          return (
            <div key={col} data-board-lane={col}
              className={`relative flex min-h-[200px] flex-col rounded-lg border border-t-[3px] bg-surface px-2 pt-2 ${COLUMN_STYLE[status].edge} border-x-hairline-soft border-b-hairline-soft`}
              onDragOver={event => {
                if (activeDrag && locateGap(event, rows.length) !== undefined) event.preventDefault()
              }}
              onDrop={event => {
                if (!activeDrag) return
                event.preventDefault()
                // 松手时重新按卡片中线命中。最后一次悬停之后可能发生自动滚动，旧下标不能用于提交。
                const gap = locateGap(event, rows.length)
                if (gap === undefined) { endDrag(); return }
                void drop(activeDrag, col, gap, rows)
              }}
              onDragLeave={event => {
                if (!event.currentTarget.contains(event.relatedTarget as Node)) clearMarker()
              }}>
              <div data-board-edge="head" className="relative flex items-center justify-between px-1.5 pb-2 pt-1 after:pointer-events-none after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 data-[drop=after]:after:bg-tone-info">
                <span className="inline-flex min-w-0 items-center gap-2 text-[12.5px] font-medium text-ink">
                  <span className={`h-2 w-2 shrink-0 rounded-full ${COLUMN_STYLE[status].dot}`} />
                  <span className="min-w-0 break-words">{column.name}</span>
                </span>
                <span className={`rounded-full px-2 font-mono text-[11px] leading-[18px] ${COLUMN_STYLE[status].count}`}>{rows.length}</span>
              </div>
              <TaskWindows rows={rows} pin={activeDrag?.id ?? pending?.id} focusKey={focusKey} render={(t, i) => (
                <div key={t.id} ref={pending?.id === t.id ? dropTarget : undefined} data-board-column={col} data-board-index={i}
                  className="relative py-[3px] after:pointer-events-none after:absolute after:inset-x-0 after:h-0.5 after:rounded-full data-[drop=before]:after:top-0 data-[drop=after]:after:bottom-0 data-[drop]:after:bg-tone-info">
                  {pending?.id === t.id && <p className="text-xs text-tone-info">临时位置 · 等待确认</p>}
                  <TaskCard t={t} reload={onMoved} msName={msName} done={t.status === 'done'} layout={layout}
                    dragging={activeDrag?.id === t.id} onOpen={onOpen} onMove={saving ? undefined : choose}
                    onQuickStatus={onQuickStatus} onDragStart={startDrag} onDragEnd={endDrag} />
                </div>
              )} />
              {/* 尾部空白由本列最后一段之后的独立区域接收，短列与长列等高时标记紧贴实际卡片。 */}
              <div data-board-edge="tail" className="relative min-h-2 grow text-center text-[12px] text-muted-soft after:pointer-events-none after:absolute after:inset-x-0 after:top-0 after:h-0.5 data-[drop=before]:after:bg-tone-info">
                {!rows.length && <p className="px-2 py-6">{activeDrag ? '放到完整列尾' : '拖动任务到这里'}</p>}
              </div>
            </div>
          )
        })}
      </div>
    </>
  )
}

/** 接收原任务、可见列快照、关闭回调和确认回调，返回触控与键盘共用的移动面板。只选择锚点不写入，原地移动禁止提交。 */
function MoveTask({ task, layout, columns, close, confirm }: {
  task: Task
  layout: BoardColumn[]
  columns: Record<string, Task[]>
  close: () => void
  confirm: (col: string, gap: number, reason?: string) => void
}) {
  const [reason, setReason] = useState('')
  const [col, setCol] = useState(visibleColumn(layout, task).id)
  const destination = layout.find(c => c.id === col)!
  // 空字符串表示用户选中的列尾，空值表示查找后尚未明确选中任何位置。
  const [before, setBefore] = useState<string | null>('')
  const [query, setQuery] = useState('')
  const visible = columns[col]
  const { options, truncated } = useMemo(() => moveOptions(visible, task.id, query), [visible, task.id, query])
  // 锚点用稳定标识表达，提交时再换算成原列的间隙。同列移除原卡的偏移交给拖动规则统一处理。
  const gap = before === null ? -1 : before ? visible.findIndex(row => row.id === before) : visible.length
  const position = gap < 0 ? null : positionForDrop(task, columnStatus(destination), visible, gap)
  return (
    <Dialog title={'移动任务 #' + task.number} description={task.title} onClose={close}>
      <div className="min-w-0 space-y-3 text-[13px] [overflow-wrap:anywhere]">
        <label className="block">目标列
          <select autoFocus className="ui-select mt-1 min-h-11 w-full min-w-0 max-w-full" value={col}
            onChange={event => { setCol(event.target.value); setBefore(''); setReason(''); setQuery('') }}>
            {layout.map(c => <option key={c.id} value={c.id}>{c.name}</option>)}
          </select>
        </label>
        {visible.length > 100 && <label className="block">查找目标任务
          <input className="ui-input mt-1 min-h-11 w-full" type="search" value={query} placeholder="标题或完整 #编号"
            onChange={event => {
              // 过滤不能把消失的选项自动改成列尾。要求重新选择，避免回车误提交。
              setQuery(event.target.value)
              setBefore(null)
            }} />
          {truncated && <span className="text-xs text-muted">仅列出前 100 项，输入完整 #编号可精确定位。</span>}
        </label>}
        <label className="block">目标位置
          <select className="ui-select mt-1 min-h-11 w-full min-w-0 max-w-full" value={before ?? 'choose-position'} onChange={event => setBefore(event.target.value)}>
            {before === null && <option value="choose-position" disabled>{options.length ? '请选择位置' : '没有匹配的任务'}</option>}
            {options.map(row => <option key={row.id} value={row.id}>在 #{row.number} {row.title} 之前</option>)}
            <option value="">{visible.some(row => row.id !== task.id) ? '最后一张可见任务之后' : '列尾'}</option>
          </select>
        </label>
        <GateLabel task={task} />
        {task.gate && !task.gate.unknown && task.status !== 'done' && col !== visibleColumn(layout, task).id &&
          <label className="block">本次向前推进的越过原因
            <input className="ui-input mt-1 min-h-11" maxLength={500} value={reason} onChange={event => setReason(event.target.value)} />
          </label>}
        <p role="status" className="text-muted">{before === null ? '请明确选择目标任务或列尾。' : position ? '将移至「' + destination.name + '」，仅按当前筛选可见的任务定位。' : '已经在此位置。'}</p>
        <div className="flex justify-end gap-2">
          <button type="button" className="ui-btn min-h-11" onClick={close}>取消</button>
          <button type="button" className="ui-btn ui-btn-primary min-h-11" disabled={!position} onClick={() => confirm(col, gap, reason.trim() || undefined)}>确认移动</button>
        </div>
      </div>
    </Dialog>
  )
}

const PRIORITY_CLS = ['', 'bg-tone-info-soft text-tone-info', 'bg-tone-warn-soft text-tone-warn', 'bg-tone-error-soft text-tone-error']
const PRIORITY_STRIPE = ['before:bg-transparent', 'before:bg-tone-info-bright', 'before:bg-tone-warn-bright', 'before:bg-tone-error-bright']

/** 接收任务、里程碑名称查询函数、展示状态和操作回调，返回可拖动卡片。打开、移动和快速改状态分别使用原生按钮，互不触发。 */
const TaskCard = memo(function TaskCard({
  layout, t, reload,
  msName,
  done,
  dragging,
  onOpen,
  onMove,
  onQuickStatus,
  onDragStart,
  onDragEnd,
}: {
  layout: BoardColumn[]
  t: Task
  reload: () => Promise<void>
  msName: (id: string) => string | undefined
  done?: boolean
  dragging: boolean
  onOpen: (task: Task) => void
  onMove?: (task: Task) => void
  onQuickStatus: (task: Task, next: TaskStatus) => void
  onDragStart: (task: Task) => void
  onDragEnd: () => void
}) {
  const overdue = isOverdue(t)
  const checks = visibleChecks(t.work)
  const linked = activeDevelopment(t.work).length
  const ms = t.milestone_id ? msName(t.milestone_id) : undefined
  // 工作列合并后没有单独的进行中去向。此时快捷操作直接显示完成，不能重复指向当前列。
  const canStart = t.status === 'todo' && layout.some(c => columnStatus(c) === 'doing') &&
    columnStatus(visibleColumn(layout, t)) === 'todo'
  const destination = t.status === 'done' ? reopenColumn(layout, t) :
    visibleColumn(layout, { status: canStart ? 'doing' : 'done' })
  const nextStatus = columnStatus(destination)
  return (
    <div
      draggable={!!onMove}
      onDragStart={(e) => {
        e.dataTransfer.effectAllowed = 'move'
        e.dataTransfer.setData('text/plain', t.id)
        onDragStart(t)
      }}
      onDragEnd={onDragEnd}
      className={`group relative cursor-pointer overflow-hidden rounded-md border bg-canvas px-3 py-2 shadow-xs before:absolute before:inset-y-0 before:left-0 before:w-[3px] ${
        done ? 'border-hairline-soft before:bg-tone-ok-bright' : overdue ? 'border-tone-error-line hover:border-tone-error-bright/60 ' + PRIORITY_STRIPE[t.priority] : 'border-hairline hover:border-hairline-strong ' + PRIORITY_STRIPE[t.priority]
      } ${dragging ? 'opacity-40' : ''}`}
    >
      <div className="flex items-start gap-2">
        <span className="shrink-0 pt-px font-mono text-[11px] text-muted-soft">#{t.number}</span>
        <button type="button" data-project-key-item data-task-return={taskKey(t)} onClick={() => onOpen(t)} aria-label={'打开任务 #' + t.number + ' ' + t.title}
          className={`min-w-0 flex-1 break-words text-left text-[13px] leading-snug after:absolute after:inset-0 ${t.status === 'done' ? 'text-muted line-through' : 'text-ink'}`}>{t.title}</button>
        {/* 平板也可能没有悬停能力。移动与快捷移列都明确显示，只在精细指针设备上压缩高度。 */}
        <button type="button" className="relative min-h-10 shrink-0 rounded px-2 text-[12px] text-muted hover:text-primary sm:pointer-fine:min-h-0 sm:pointer-fine:px-1"
          onClick={() => onMove?.(t)} disabled={!onMove} aria-label={'移动任务 #' + t.number}>移动</button>
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation()
            if (t.gate && t.status !== 'done') { onOpen(t); return }
            onQuickStatus(t, nextStatus)
          }}
          disabled={!onMove}
          className="relative min-h-10 max-w-[35%] shrink-0 break-words rounded px-1 text-[11px] sm:pointer-fine:min-h-0 text-muted hover:bg-surface hover:text-primary"
          title={`快捷移至「${destination.name}」`}
        >
          → {destination.name}
        </button>
      </div>
      {t.end_reason === 'cancelled' && <p className="text-[12px] text-muted">已取消 · 不计进度</p>}
      {t.iteration_label && <p className="truncate text-[12px] text-muted">迭代 · {t.iteration_label}</p>}
      <GateLabel task={t} />
      {linked > 0 && <p className="text-xs text-muted">研发关联 {linked} 项 · {t.work?.acceptance?.trim() ? '已记录验收结果' : '未填写验收结果'}</p>}
      {t.work?.source_todo && <p className="text-xs text-muted">由个人待办转入</p>}
      {linked > 0 && <TaskDelivery task={t} reload={reload} />}
      {t.schedulable && <TodayPlan key={t.id} task={t} />}
      {(t.work?.parent_task_id || checks.length > 0 || !!t.work?.estimate) && <div className="flex flex-wrap gap-2 text-[12px] text-muted">
        {t.work?.parent_task_id && (t.parent_unavailable ? <span className="text-tone-warn">父任务待核对</span> : <span className="truncate" title={t.parent_label}>{t.parent_label ? `父任务 ${t.parent_label}` : '子任务'}</span>)}
        {!!t.work?.estimate && <span>{t.work.estimate} 点</span>}
        {!!checks.length && <span>检查项 {checks.filter(([, item]) => item.done).length}/{checks.length}</span>}
      </div>}
      {t.description.trim() && (
        <p className={`mt-1 line-clamp-2 whitespace-pre-line pl-6 text-[12px] leading-relaxed ${t.status === 'done' ? 'text-muted-soft' : 'text-muted'}`}>
          {t.description.trim()}
        </p>
      )}
      {(t.due_at || ms || (t.task_type && t.task_type !== 'general') || t.priority > 0 || (t.commits?.length || 0) > 0) && (
        <div className="mt-1.5 flex flex-wrap items-center gap-x-2.5 gap-y-1 pl-6 text-[11.5px] text-muted">
          <TaskTypeBadge kind={t.task_type} />
          {t.priority > 0 && <span className={`rounded-sm px-1.5 font-medium leading-[18px] ${PRIORITY_CLS[t.priority]}`}>{PRIORITY_LABEL[t.priority]}优先</span>}
          {t.due_at && (
            <span className={`inline-flex items-center gap-1 ${overdue ? 'rounded-sm bg-tone-error-soft px-1.5 font-medium leading-[18px] text-tone-error' : ''}`}>
              <CalendarDays className="h-3 w-3" />
              {dueLabel(t.due_at, t.all_day)}
              {overdue && ' · 已过期'}
            </span>
          )}
          {ms && (
            <span className="inline-flex min-w-0 items-center gap-1" style={{ color: projectColor(t.milestone_id!).fg }}>
              <Flag className="h-3 w-3 shrink-0" />
              <span className="truncate">{ms}</span>
            </span>
          )}
          {(t.commits?.length || 0) > 0 && (
            <span className="inline-flex items-center gap-1" title={t.closed_by_commit ? '由提交关闭' : '关联提交'}>
              <GitCommitHorizontal className="h-3 w-3" />
              {t.commits!.length}
            </span>
          )}
        </div>
      )}
    </div>
  )
})

/**
 * 根据项目、原需求、AI 可用性、已有任务、默认类型、里程碑和关闭、刷新回调展示拆分候选编辑器，返回 React 元素。
 * 首次失败后保留剩余候选，写入期间禁止修改本次确认范围或关闭窗口。
 */
function AIDecomposeDialog({
  projectName, source, allowAI, existing, refresh, iteration,
  projectId,
  milestones,
  defaultType,
  defaultMilestoneId,
  onClose,
  onCreated,
}: {
  projectName: string
  source?: Requirement
  allowAI: boolean
  iteration?: import('./api').Iteration
  existing: Task[]
  refresh: () => void
  projectId: string
  milestones: Milestone[]
  defaultType: TaskType
  defaultMilestoneId: string
  onClose: () => void
  onCreated: () => void
}) {
  const { notify } = useShell()
  // 只预填标题、背景和验收条件。资料引用与验收结论不自动进入外发内容，实际发送仍需单独核对。
  const [prompt, setPrompt] = useState(() => source ? [source.title, source.background, source.criteria].filter(Boolean).join('\n') : '')
  const [milestoneId, setMilestoneId] = useState(defaultMilestoneId)
  const [items, setItems] = useState<Candidate[]>([])
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [err, setErr] = useState('')

  const writing = useRef(false)
  const [accepted, setAccepted] = useState(0)
  const selected = items.filter((item) => item.checked && item.title.trim())
  const generation = useRef<AbortController | null>(null)
  // 项目切换时同步释放旧请求标识，否则被中止的请求会拦住下一项目的生成。
  useEffect(() => {
    setLoading(false)
    return () => {
      generation.current?.abort()
      generation.current = null
    }
  }, [projectId])
  /** 无参数及返回值。暂停或撤权只中止在途拆解，不回滚已采纳的任务，也不影响正在编辑和保存的候选。 */
  const stopGeneration = () => {
    generation.current?.abort()
    generation.current = null
    setLoading(false)
  }
  useAIInvalidation(stopGeneration)
  useResourceSuspension(stopGeneration)

  /** 接收 item（候选任务）并返回同名提示。名称不是唯一键，允许明确选择同名的不同工作。 */
  function duplicate(item: Candidate) {
    const name = item.title.trim().toLowerCase()
    if (!name) return ''
    const match = existing.find(row => row.title.trim().toLowerCase() === name)
    if (match) return '与已有任务 #' + match.number + ' 同名，请核对是否需要新建'
    return items.some(row => row !== item && row.title.trim().toLowerCase() === name) ? '本批中有同名候选' : ''
  }

  /** 无参数和返回值。手工录入和生成的候选共用相同回执流程，随机源不可用时保留原列表。 */
  function addManual() {
    try {
      const next = candidate({ title: '', description: '', priority: 0 })
      setItems(prev => [...prev, { ...next, task_type: defaultType }])
    } catch (error) { setErr(error instanceof Error ? error.message : '无法创建操作号') }
  }

  /** 接收外发授权（AIApproval），返回 Promise<void>。生成失败保留现有候选，避免覆盖已经部分提交的批次。 */
  const generate = async (approval: AIApproval) => {
    if (!prompt.trim() || loading || writing.current || accepted || generation.current) return
    const ctrl = new AbortController()
    generation.current = ctrl
    setLoading(true)
    setErr('')
    try {
      const r = await projectAiApi.decomposePlan(projectId, prompt.trim(), milestoneId, approval.confirmation, ctrl.signal)
      if (ctrl.signal.aborted) return
      // 生成结果只追加，避免清除已经编辑过的手工候选或重用它们的操作号。
      const generated = (r.tasks || []).map(item => ({ ...candidate(item), task_type: defaultType }))
      setItems(prev => [...prev, ...generated])
    } catch (e: any) {
      if (!ctrl.signal.aborted) setErr(e.message || '拆解失败')
    } finally {
      if (generation.current === ctrl) {
        generation.current = null
        setLoading(false)
      }
    }
  }

  /** 无参数。返回 Promise<void>，每项确认后立即移除，失败不自动重放请求。 */
  const commit = async () => {
    if (!selected.length || loading || writing.current) return
    writing.current = true
    setSaving(true)
    setErr('')
    try {
      await acceptCandidates(selected, (t) => planApi.createTask(projectId, {
        dependency_edit: { task_ids: t.prerequisites, blocked: false, waiting: false },
        task_type: t.task_type, title: t.title.trim(), description: t.description.trim(), status: 'todo', priority: t.priority,
        iteration_id: iteration?.id, milestone_id: milestoneId, due_at: t.due, all_day: true, remind_minutes: NO_REMINDER,
      }, t.operation, source?.id), (operation) => {
        setItems((prev) => prev.filter((t) => t.operation !== operation))
        setAccepted((count) => count + 1)
      })
      notify('已创建 ' + (accepted + selected.length) + ' 个任务')
      onCreated()
    } catch (error) {
      refresh()
      setErr(error instanceof Error ? error.message : '创建失败，请核对后继续')
    } finally {
      writing.current = false
      setSaving(false)
    }
  }

  return (
    <Dialog
      title={source ? '拆分任务 · ' + source.title : 'AI 拆解需求为看板任务'}
      description={'所属项目 · ' + projectName + (iteration ? ' · 迭代 ' + iteration.title : '') + (source ? '。创建成功后自动关联此需求。' : '')}
      onClose={() => { if (!writing.current) onClose() }}
      wide="xl"
      footer={
        <>
          <button type="button" className="ui-btn" disabled={saving} onClick={onClose}>
            取消
          </button>
          {items.length > 0 && (
            <button
              type="button"
              className="ui-btn ui-btn-primary"
              disabled={saving || loading || selected.length === 0}
              onClick={() => void commit()}
            >
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {accepted ? '继续创建' : '批量创建'} ({selected.length})
            </button>
          )}
        </>
      }
    >
      <fieldset disabled={saving || loading} className="min-w-0 space-y-4">
        <div className="space-y-2">
          {allowAI && <textarea
            aria-label="待确认的 AI 拆解内容"
            className="ui-textarea min-h-[96px]"
            placeholder="例如：为项目补充 OAuth2 登录与角色权限管理，支持 GitHub 和 Google 两种登录方式，并补齐审计日志与集成测试…"
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
          />}
          <div className="flex flex-wrap items-center justify-between gap-2">
            <select className="ui-select h-8 w-auto text-[12.5px]" value={milestoneId} onChange={(e) => setMilestoneId(e.target.value)}>
              <option value="">不关联里程碑</option>
              {milestones.map((m) => (
                <option key={m.id} value={m.id}>
                  归属里程碑：{m.title}
                </option>
              ))}
            </select>
            <button type="button" className="ui-btn h-8" onClick={addManual}>手工添加任务</button>
            {allowAI && <AIReviewButton type="button" className="ui-btn ui-btn-primary h-8" disabled={loading || !!accepted || !prompt.trim()} url={projectAiApi.decomposeUrl(projectId)}
              input={{ prompt: prompt.trim(), milestone_id: milestoneId }} onSend={generate}>
              {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
              {items.length > 0 ? '追加 AI 候选' : 'AI 拆解'}
            </AIReviewButton>}
          </div>
        </div>

        {accepted > 0 && <p role="status" className="text-[13px] text-muted">已创建 {accepted} 项，已从列表移除。剩余候选仅保留在当前窗口。</p>}
        {err && <Notice tone="error">{err}</Notice>}

        {items.length > 0 && (
          <div className="space-y-2">
            <div className="text-[12px] font-medium text-muted">预览任务 · 可逐项选择类型、优先级和已有前置任务</div>
            <div className="max-h-[42vh] space-y-2 overflow-y-auto pr-1">
              {items.map((it, idx) => (
                <div key={it.operation} className="flex items-start gap-2.5 rounded-lg border border-hairline-soft bg-surface/60 p-2.5">
                  <input
                    type="checkbox"
                    className="mt-2"
                    checked={it.checked}
                    onChange={(e) => setItems(items.map((x, j) => (j === idx ? { ...x, checked: e.target.checked } : x)))}
                  />
                  <div className="min-w-0 flex-1 space-y-1.5">
                    {duplicate(it) && <p className="text-[12px] text-tone-warn">{duplicate(it)}</p>}
                    <div className="flex flex-wrap items-center gap-2">
                      <input
                        className="ui-input h-8 min-w-[160px] flex-1 text-[13px]"
                        aria-label={'候选任务 ' + (idx + 1) + ' 的标题'} placeholder="任务标题"
                        value={it.title}
                        onChange={(e) => setItems(items.map((x, j) => (j === idx ? { ...x, title: e.target.value } : x)))}
                      />
                      <select aria-label={'候选任务 ' + (idx + 1) + ' 的类型'} className="ui-select h-8 w-24 text-[12px]"
                        value={it.task_type} onChange={event => setItems(items.map((item, index) =>
                          index === idx ? { ...item, task_type: event.target.value as TaskType } : item))}>
                        <TaskTypeOptions />
                      </select>
                      <select
                        className="ui-select h-8 w-24 text-[12px]"
                        value={it.priority}
                        onChange={(e) => setItems(items.map((x, j) => (j === idx ? { ...x, priority: Number(e.target.value) as 0 | 1 | 2 | 3 } : x)))}
                      >
                        <option value={0}>无优先</option>
                        <option value={1}>低优先</option>
                        <option value={2}>中优先</option>
                        <option value={3}>高优先</option>
                      </select>
                      {it.suggested_due_days ? <span className="text-[11.5px] text-muted">+{it.suggested_due_days}天</span> : null}
                    </div>
                    <Prerequisites rows={existing} ids={it.prerequisites}
                      change={ids => setItems(items.map((x, j) => j === idx ? { ...x, prerequisites: ids } : x))} />
                    <input
                      className="ui-input h-7 text-[12px] text-muted"
                      value={it.description}
                      placeholder="任务说明（可选）"
                      onChange={(e) => setItems(items.map((x, j) => (j === idx ? { ...x, description: e.target.value } : x)))}
                    />
                  </div>
                </div>
              ))}
            </div>
          </div>
        )}
      </fieldset>
    </Dialog>
  )
}
