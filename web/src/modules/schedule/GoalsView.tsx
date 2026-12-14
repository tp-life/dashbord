import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  AlertCircle,
  CheckCircle2,
  Compass,
  FolderGit2,
  Loader2,
  NotebookPen,
  PauseCircle,
  Pencil,
  Plus,
  Sparkles,
  Target,
  Trash2,
} from 'lucide-react'
import { useShell } from '../../shell/context'
import { useLiveEvent } from '../../shell/live'
import { Dialog, Field } from '../../ui/forms'
import { MeterBar, Segmented } from '../../ui/kit'
import {
  GOAL_HORIZON_LABEL,
  GOAL_STATUS_LABEL,
  goalsApi,
  localDateKey,
  type BreakdownMilestone,
  type BreakdownResult,
  type BreakdownTodo,
  type Goal,
  type GoalHorizon,
  type GoalInput,
  type GoalStatus,
} from './api'

interface ProjectLite {
  id: string
  name: string
}

const PRIO_BADGE: Record<number, { label: string; cls: string }> = {
  3: { label: 'P3 高', cls: 'bg-tone-error-soft text-tone-error' },
  2: { label: 'P2 中', cls: 'bg-tone-warn-soft text-tone-warn' },
  1: { label: 'P1 低', cls: 'bg-tone-info-soft text-tone-info' },
  0: { label: '普通', cls: 'bg-surface-sunken text-muted' },
}

export function GoalsView({
  active = true,
  projects,
  onChanged,
  onOpenPlanToday,
}: {
  active?: boolean
  projects: ProjectLite[]
  onChanged?: () => void
  onOpenPlanToday?: () => void
}) {
  const { notify, confirm } = useShell()
  const [goals, setGoals] = useState<Goal[] | null>(null)
  const [statusFilter, setStatusFilter] = useState<'active' | 'all' | 'done'>('active')
  const [editing, setEditing] = useState<{ goal?: Goal; parentId?: string } | null>(null)
  const [breakingGoal, setBreakingGoal] = useState<Goal | null>(null)

  const load = useCallback(async () => {
    try {
      const list = await goalsApi.list()
      setGoals(list)
    } catch (e: any) {
      notify(e.message || '加载目标失败', true)
      setGoals((p) => p ?? [])
    }
  }, [notify])

  useEffect(() => {
    if (!active) return
    void load()
  }, [active, load])

  useLiveEvent((m) => {
    if (!active) return
    if (m.type === 'schedule.changed' || m.type === 'todos.changed' || m.type === 'projects.changed' || m.type === 'reset') {
      void load()
    }
  })

  const projectNameById = useMemo(() => Object.fromEntries(projects.map((p) => [p.id, p.name])), [projects])

  const { roots, childrenByParent } = useMemo(() => {
    const all = goals || []
    const visible = all.filter((g) => {
      if (statusFilter === 'active') return g.status === 'active' || g.status === 'paused'
      if (statusFilter === 'done') return g.status === 'done' || g.status === 'archived'
      return true
    })
    const byId = new Set(visible.map((g) => g.id))
    const children: Record<string, Goal[]> = {}
    const top: Goal[] = []
    for (const g of visible) {
      if (g.parent_id && byId.has(g.parent_id)) {
        ;(children[g.parent_id] ||= []).push(g)
      } else {
        top.push(g)
      }
    }
    return { roots: top, childrenByParent: children }
  }, [goals, statusFilter])

  const toggleGoalDone = async (g: Goal) => {
    const nextStatus: GoalStatus = g.status === 'done' ? 'active' : 'done'
    try {
      await goalsApi.update(g.id, { status: nextStatus })
      notify(nextStatus === 'done' ? `已完成目标「${g.title}」` : `已恢复目标「${g.title}」`)
      await load()
      onChanged?.()
    } catch (e: any) {
      notify(e.message || '更新失败', true)
    }
  }

  const removeGoal = (g: Goal) => {
    confirm({
      title: `删除目标「${g.title}」？`,
      description: '已关联的个人待办不会被删除，只会取消与该目标的关联；若有短期阶段子目标，它们会提升为顶层目标。',
      confirmLabel: '确认删除',
      danger: true,
      onConfirm: async () => {
        await goalsApi.remove(g.id, false)
        notify(`已删除目标「${g.title}」`)
        await load()
        onChanged?.()
      },
    })
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Segmented
          value={statusFilter}
          onChange={(v) => setStatusFilter(v as 'active' | 'all' | 'done')}
          options={[
            { value: 'active', label: '进行中 / 暂停' },
            { value: 'done', label: '已完成' },
            { value: 'all', label: '全部' },
          ]}
        />
        <div className="flex items-center gap-2">
          {onOpenPlanToday && (
            <button type="button" className="ui-btn h-8 text-[12.5px]" onClick={onOpenPlanToday}>
              <Sparkles className="h-3.5 w-3.5 text-primary" /> 基于目标规划今日
            </button>
          )}
          <button type="button" className="ui-btn ui-btn-primary h-8 text-[12.5px]" onClick={() => setEditing({})}>
            <Plus className="h-3.5 w-3.5" /> 新建目标
          </button>
        </div>
      </div>

      {goals === null ? (
        <div className="ui-card space-y-3 p-5" aria-busy="true">
          <div className="ui-skeleton h-5 w-1/3" />
          <div className="ui-skeleton h-16 w-full" />
        </div>
      ) : roots.length === 0 ? (
        <div className="ui-card flex flex-col items-center justify-center gap-3 px-6 py-12 text-center">
          <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-primary-soft text-primary">
            <Compass className="h-5 w-5" />
          </div>
          <div>
            <div className="text-[14px] font-medium text-ink">还没有设定目标</div>
            <p className="mt-1 max-w-md text-[12.5px] text-muted">
              写下你的远期方向（如季度/年度目标）或短期阶段目标，AI 就能每天帮你挑出最该推进的具体行动。
            </p>
          </div>
          <button type="button" className="ui-btn ui-btn-primary h-8 text-[12.5px]" onClick={() => setEditing({})}>
            <Plus className="h-3.5 w-3.5" /> 创建第一个目标
          </button>
        </div>
      ) : (
        <div className="space-y-3">
          {roots.map((g) => {
            const kids = childrenByParent[g.id] || []
            const prio = PRIO_BADGE[g.priority] || PRIO_BADGE[0]
            const prog = g.progress ?? 0
            return (
              <div key={g.id} className="ui-card overflow-hidden">
                <div className="p-4">
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <button
                          type="button"
                          onClick={() => void toggleGoalDone(g)}
                          title={g.status === 'done' ? '标记为进行中' : '标记为已完成'}
                          className={`rounded-full p-0.5 transition-colors ${g.status === 'done' ? 'text-tone-ok' : 'text-muted hover:text-primary'}`}
                        >
                          {g.status === 'done' ? (
                            <CheckCircle2 className="h-4 w-4" />
                          ) : g.status === 'paused' ? (
                            <PauseCircle className="h-4 w-4 text-tone-warn" />
                          ) : (
                            <Target className="h-4 w-4" />
                          )}
                        </button>
                        <h3 className={`text-[15px] font-semibold ${g.status === 'done' ? 'text-muted line-through' : 'text-ink'}`}>{g.title}</h3>
                        <span className="rounded-full bg-surface-sunken px-2 py-0.5 text-[11px] text-muted">{GOAL_HORIZON_LABEL[g.horizon] || g.horizon}</span>
                        <span className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${prio.cls}`}>{prio.label}</span>
                        {g.status !== 'active' && (
                          <span className="rounded-full bg-surface-sunken px-2 py-0.5 text-[11px] text-muted">{GOAL_STATUS_LABEL[g.status]}</span>
                        )}
                        {g.target_date && (
                          <span className="font-mono text-[11.5px] text-muted">截止 {localDateKey(new Date(g.target_date))}</span>
                        )}
                        {(g.stalled_days ?? 0) >= 7 && g.status === 'active' && (
                          <span className="inline-flex items-center gap-1 rounded-full bg-tone-warn-soft px-2 py-0.5 text-[11px] font-medium text-tone-warn">
                            <AlertCircle className="h-3 w-3" /> 已停滞 {g.stalled_days} 天
                          </span>
                        )}
                      </div>
                      {g.description && <p className="mt-1.5 text-[12.5px] text-body">{g.description}</p>}
                      <div className="mt-2.5 flex flex-wrap items-center gap-3 text-[12px] text-muted">
                        <div className="flex min-w-[160px] flex-1 items-center gap-2 sm:max-w-[260px]">
                          <MeterBar value={prog} />
                          <span className="w-9 shrink-0 font-mono text-[11.5px] tabular-nums text-ink">{prog}%</span>
                        </div>
                        <span className="font-mono text-[11.5px]">
                          待办 {g.todo_done ?? 0}/{g.todo_total ?? 0}
                        </span>
                        {g.project_id && projectNameById[g.project_id] && (
                          <span className="inline-flex items-center gap-1 rounded bg-surface-sunken px-1.5 py-0.5 text-[11px]">
                            <FolderGit2 className="h-3 w-3" /> {projectNameById[g.project_id]}
                          </span>
                        )}
                        {g.note_id && (
                          <span className="inline-flex items-center gap-1 rounded bg-surface-sunken px-1.5 py-0.5 text-[11px]">
                            <NotebookPen className="h-3 w-3" /> 已关联笔记
                          </span>
                        )}
                      </div>
                    </div>

                    <div className="flex shrink-0 flex-wrap items-center gap-1">
                      <button
                        type="button"
                        className="ui-btn h-7 px-2 text-[11.5px]"
                        onClick={() => setBreakingGoal(g)}
                        title="AI 拆解为阶段目标或具体待办"
                      >
                        <Sparkles className="h-3 w-3 text-primary" /> AI 拆解
                      </button>
                      {!g.parent_id && (
                        <button
                          type="button"
                          className="ui-btn h-7 px-2 text-[11.5px]"
                          onClick={() => setEditing({ parentId: g.id })}
                          title="添加短期阶段目标"
                        >
                          <Plus className="h-3 w-3" /> 阶段
                        </button>
                      )}
                      <button type="button" className="ui-icon-btn h-7 w-7" title="编辑目标" onClick={() => setEditing({ goal: g })}>
                        <Pencil className="h-3.5 w-3.5" />
                      </button>
                      <button type="button" className="ui-icon-btn h-7 w-7 text-muted hover:text-tone-error" title="删除目标" onClick={() => removeGoal(g)}>
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                </div>

                {/* Nested short-term stage milestones */}
                {kids.length > 0 && (
                  <div className="divide-y divide-hairline-soft border-t border-hairline-soft bg-surface/60">
                    {kids.map((c) => {
                      const cProg = c.progress ?? 0
                      return (
                        <div key={c.id} className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 pl-9">
                          <div className="flex min-w-0 flex-1 items-center gap-2">
                            <button
                              type="button"
                              onClick={() => void toggleGoalDone(c)}
                              className={c.status === 'done' ? 'text-tone-ok' : 'text-muted hover:text-primary'}
                            >
                              <CheckCircle2 className="h-3.5 w-3.5" />
                            </button>
                            <span className={`truncate text-[13px] ${c.status === 'done' ? 'text-muted line-through' : 'font-medium text-ink'}`}>
                              {c.title}
                            </span>
                            <span className="rounded bg-surface-sunken px-1.5 py-0.5 text-[10.5px] text-muted">{GOAL_HORIZON_LABEL[c.horizon]}</span>
                            {c.target_date && <span className="font-mono text-[11px] text-muted">{c.target_date.slice(0, 10)}</span>}
                          </div>
                          <div className="flex items-center gap-2">
                            <span className="font-mono text-[11.5px] text-muted">
                              {cProg}% ({c.todo_done ?? 0}/{c.todo_total ?? 0})
                            </span>
                            <button type="button" className="ui-btn h-6 px-2 text-[11px]" onClick={() => setBreakingGoal(c)}>
                              拆待办
                            </button>
                            <button type="button" className="ui-icon-btn h-6 w-6" onClick={() => setEditing({ goal: c })}>
                              <Pencil className="h-3 w-3" />
                            </button>
                            <button type="button" className="ui-icon-btn h-6 w-6 hover:text-tone-error" onClick={() => removeGoal(c)}>
                              <Trash2 className="h-3 w-3" />
                            </button>
                          </div>
                        </div>
                      )
                    })}
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}

      {editing && (
        <GoalDialog
          goal={editing.goal}
          parentId={editing.parentId}
          topGoals={(goals || []).filter((g) => !g.parent_id && g.id !== editing.goal?.id)}
          projects={projects}
          onClose={() => setEditing(null)}
          onSaved={async () => {
            setEditing(null)
            await load()
            onChanged?.()
          }}
        />
      )}

      {breakingGoal && (
        <GoalBreakdownDialog
          goal={breakingGoal}
          onClose={() => setBreakingGoal(null)}
          onApplied={async () => {
            setBreakingGoal(null)
            await load()
            onChanged?.()
          }}
        />
      )}
    </div>
  )
}

function GoalDialog({
  goal,
  parentId,
  topGoals,
  projects,
  onClose,
  onSaved,
}: {
  goal?: Goal
  parentId?: string
  topGoals: Goal[]
  projects: ProjectLite[]
  onClose: () => void
  onSaved: () => void
}) {
  const { notify } = useShell()
  const [title, setTitle] = useState(goal?.title || '')
  const [description, setDescription] = useState(goal?.description || '')
  const [pId, setPId] = useState(goal?.parent_id ?? parentId ?? '')
  const [horizon, setHorizon] = useState<GoalHorizon>(goal?.horizon || (parentId ? 'monthly' : 'quarterly'))
  const [status, setStatus] = useState<GoalStatus>(goal?.status || 'active')
  const [priority, setPriority] = useState<number>(goal?.priority ?? 2)
  const [targetDate, setTargetDate] = useState(goal?.target_date ? localDateKey(new Date(goal.target_date)) : '')
  const [progressMode, setProgressMode] = useState<'auto' | 'manual'>(goal?.progress_mode || 'auto')
  const [manualProgress, setManualProgress] = useState<number>(goal?.manual_progress ?? 0)
  const [projectId, setProjectId] = useState(goal?.project_id || '')
  const [saving, setSaving] = useState(false)

  const submit = async () => {
    if (!title.trim()) {
      notify('请填写目标标题', true)
      return
    }
    setSaving(true)
    try {
      const payload: GoalInput = {
        parent_id: pId,
        title: title.trim(),
        description: description.trim(),
        horizon,
        status,
        priority,
        target_date: targetDate ? new Date(`${targetDate}T00:00:00`).toISOString() : null,
        progress_mode: progressMode,
        manual_progress: manualProgress,
        project_id: projectId,
      }
      if (goal) {
        await goalsApi.update(goal.id, payload)
        notify('目标已更新')
      } else {
        await goalsApi.create(payload)
        notify('目标已创建')
      }
      onSaved()
    } catch (e: any) {
      notify(e.message || '保存失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open onClose={onClose} title={goal ? '编辑目标' : parentId ? '新建短期阶段目标' : '新建远期 / 短期目标'}>
      <div className="space-y-3.5">
        <Field label="目标标题">
          <input
            type="text"
            autoFocus
            className="ui-input"
            placeholder="例如：三个月掌握 Rust 异步编程 / 本月完成个人健康作息重建"
            value={title}
            onChange={(e) => setTitle(e.target.value)}
          />
        </Field>
        <Field label="目标说明 / 验收标准（可选）">
          <textarea
            rows={3}
            className="ui-input"
            placeholder="写清做到什么程度算达成，AI 拆解和日常规划会更精准"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
          />
        </Field>
        <div className="grid grid-cols-2 gap-3">
          <Field label="周期">
            <select className="ui-input" value={horizon} onChange={(e) => setHorizon(e.target.value as GoalHorizon)}>
              {(Object.keys(GOAL_HORIZON_LABEL) as GoalHorizon[]).map((h) => (
                <option key={h} value={h}>
                  {GOAL_HORIZON_LABEL[h]}
                </option>
              ))}
            </select>
          </Field>
          <Field label="优先级">
            <select className="ui-input" value={priority} onChange={(e) => setPriority(Number(e.target.value))}>
              <option value={3}>高（P3）</option>
              <option value={2}>中（P2）</option>
              <option value={1}>低（P1）</option>
              <option value={0}>普通</option>
            </select>
          </Field>
        </div>
        <div className="grid grid-cols-2 gap-3">
          <Field label="隶属远期目标（可选）">
            <select className="ui-input" value={pId} onChange={(e) => setPId(e.target.value)}>
              <option value="">顶层目标（无上级）</option>
              {topGoals.map((g) => (
                <option key={g.id} value={g.id}>
                  {g.title}
                </option>
              ))}
            </select>
          </Field>
          <Field label="目标截止日期（可选）">
            <input type="date" className="ui-input font-mono" value={targetDate} onChange={(e) => setTargetDate(e.target.value)} />
          </Field>
        </div>
        <div className="grid grid-cols-2 gap-3">
          <Field label="关联项目（可选）">
            <select className="ui-input" value={projectId} onChange={(e) => setProjectId(e.target.value)}>
              <option value="">不关联项目</option>
              {projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
          </Field>
          <Field label="状态">
            <select className="ui-input" value={status} onChange={(e) => setStatus(e.target.value as GoalStatus)}>
              {(Object.keys(GOAL_STATUS_LABEL) as GoalStatus[]).map((s) => (
                <option key={s} value={s}>
                  {GOAL_STATUS_LABEL[s]}
                </option>
              ))}
            </select>
          </Field>
        </div>
        <div className="grid grid-cols-2 gap-3">
          <Field label="进度计算方式">
            <select className="ui-input" value={progressMode} onChange={(e) => setProgressMode(e.target.value as 'auto' | 'manual')}>
              <option value="auto">自动（按关联待办/子目标）</option>
              <option value="manual">手动设定进度</option>
            </select>
          </Field>
          {progressMode === 'manual' && (
            <Field label={`当前进度：${manualProgress}%`}>
              <input
                type="range"
                min={0}
                max={100}
                step={5}
                className="w-full accent-[var(--color-primary)]"
                value={manualProgress}
                onChange={(e) => setManualProgress(Number(e.target.value))}
              />
            </Field>
          )}
        </div>
        <div className="flex justify-end gap-2 pt-2">
          <button type="button" className="ui-btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={saving} onClick={() => void submit()}>
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存
          </button>
        </div>
      </div>
    </Dialog>
  )
}

function GoalBreakdownDialog({ goal, onClose, onApplied }: { goal: Goal; onClose: () => void; onApplied: () => void }) {
  const { notify } = useShell()
  const [loading, setLoading] = useState(true)
  const [res, setRes] = useState<BreakdownResult | null>(null)
  const [selMs, setSelMs] = useState<boolean[]>([])
  const [selTodos, setSelTodos] = useState<boolean[]>([])
  const [applying, setApplying] = useState(false)

  useEffect(() => {
    setLoading(true)
    goalsApi
      .breakdown(goal.id, goal.parent_id ? 'todos' : 'both')
      .then((r) => {
        setRes(r)
        setSelMs(r.milestones.map(() => true))
        setSelTodos(r.todos.map(() => true))
      })
      .catch((e: any) => notify(e.message || '目标拆解失败', true))
      .finally(() => setLoading(false))
  }, [goal.id, goal.parent_id, notify])

  const apply = async () => {
    if (!res) return
    setApplying(true)
    try {
      const milestones: BreakdownMilestone[] = res.milestones.filter((_, i) => selMs[i])
      const todos: BreakdownTodo[] = res.todos.filter((_, i) => selTodos[i])
      await goalsApi.applyBreakdown(goal.id, { milestones, todos })
      notify(`已采纳 ${milestones.length} 个阶段目标、${todos.length} 条待办`)
      onApplied()
    } catch (e: any) {
      notify(e.message || '采纳失败', true)
    } finally {
      setApplying(false)
    }
  }

  return (
    <Dialog open onClose={onClose} title={`AI 拆解目标：${goal.title}`} wide>
      {loading ? (
        <div className="flex items-center justify-center gap-2 py-10 text-[13px] text-muted">
          <Loader2 className="h-4 w-4 animate-spin text-primary" /> 正在为您拆解可执行步骤…
        </div>
      ) : !res ? (
        <div className="py-8 text-center text-[13px] text-muted">暂时无法拆解，请稍后重试。</div>
      ) : (
        <div className="space-y-4">
          {res.milestones.length > 0 && (
            <div className="space-y-2">
              <div className="text-[12px] font-medium text-muted">建议短期阶段目标</div>
              {res.milestones.map((m, i) => (
                <label key={i} className="flex cursor-pointer items-start gap-2.5 rounded-lg border border-hairline bg-surface p-2.5 text-[13px]">
                  <input
                    type="checkbox"
                    className="mt-1"
                    checked={selMs[i] ?? false}
                    onChange={(e) => setSelMs((prev) => prev.map((v, idx) => (idx === i ? e.target.checked : v)))}
                  />
                  <div className="min-w-0 flex-1">
                    <div className="font-medium text-ink">{m.title}</div>
                    {m.description && <div className="text-[12px] text-muted">{m.description}</div>}
                  </div>
                </label>
              ))}
            </div>
          )}

          {res.todos.length > 0 && (
            <div className="space-y-2">
              <div className="text-[12px] font-medium text-muted">建议具体待办（落库并关联到该目标）</div>
              {res.todos.map((t, i) => (
                <label key={i} className="flex cursor-pointer items-start gap-2.5 rounded-lg border border-hairline bg-canvas p-2.5 text-[13px]">
                  <input
                    type="checkbox"
                    className="mt-1"
                    checked={selTodos[i] ?? false}
                    onChange={(e) => setSelTodos((prev) => prev.map((v, idx) => (idx === i ? e.target.checked : v)))}
                  />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <span className="font-medium text-ink">{t.title}</span>
                      {t.est_minutes > 0 && <span className="font-mono text-[11px] text-muted">{t.est_minutes}m</span>}
                    </div>
                    {t.description && <div className="text-[12px] text-muted">{t.description}</div>}
                  </div>
                </label>
              ))}
            </div>
          )}

          <div className="flex items-center justify-between border-t border-hairline-soft pt-3">
            <span className="text-[11.5px] text-muted-soft">{res.model === 'rule-fallback' ? '本地规则建议' : `模型：${res.model}`}</span>
            <div className="flex gap-2">
              <button type="button" className="ui-btn" onClick={onClose}>
                取消
              </button>
              <button type="button" className="ui-btn ui-btn-primary" disabled={applying} onClick={() => void apply()}>
                {applying && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                采纳选中项
              </button>
            </div>
          </div>
        </div>
      )}
    </Dialog>
  )
}
