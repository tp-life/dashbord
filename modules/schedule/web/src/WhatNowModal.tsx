import { useEffect, useState } from 'react'
import { ArrowUpRight, Check, Clock, Compass, Loader2, Plus, Sparkles, Zap } from 'lucide-react'
import { useShell } from './runtime'
import { Dialog } from '@workbench/ui'
import {
  PLANNER_SOURCE_META,
  plannerApi,
  todoApi,
  type PlannerSettingsResponse,
  type PlannerSources,
  type WhatNowOption,
  type WhatNowResponse,
} from './api'
import { startOfDay } from './dates'
import { openPlanItem, planItemHasTarget, resolveItemTargets } from './planItemLink'
import { PlanTargetChips } from './PlanTargetChips'

const MINUTES_PRESETS = [15, 30, 60, 120] as const
const ENERGY_OPTIONS: { id: 'low' | 'medium' | 'high'; label: string; hint: string }[] = [
  { id: 'low', label: '精力偏低', hint: '低阻力 / 整理 / 复习' },
  { id: 'medium', label: '精力正常', hint: '常规推进' },
  { id: 'high', label: '精力充沛', hint: '攻坚核心任务' },
]

export function WhatNowModal({
  initialSources,
  onClose,
  onTodoAdded,
}: {
  initialSources?: PlannerSources
  onClose: () => void
  onTodoAdded?: () => void
}) {
  const { notify } = useShell()
  const [minutes, setMinutes] = useState<number>(30)
  const [energy, setEnergy] = useState<'low' | 'medium' | 'high'>('medium')
  const [moodNote, setMoodNote] = useState('')
  const [settingsResp, setSettingsResp] = useState<PlannerSettingsResponse | null>(null)
  const [sources, setSources] = useState<PlannerSources | null>(initialSources || null)
  const [showSources, setShowSources] = useState(false)
  const [loading, setLoading] = useState(false)
  const [result, setResult] = useState<WhatNowResponse | null>(null)
  const [addingIdx, setAddingIdx] = useState<number | null>(null)

  useEffect(() => {
    plannerApi.getSettings().then(
      (r) => {
        setSettingsResp(r)
        if (!initialSources) setSources(r.settings.sources)
      },
      () => {},
    )
  }, [initialSources])

  const run = async () => {
    setLoading(true)
    try {
      const resp = await plannerApi.whatNow({
        available_minutes: minutes,
        energy,
        mood_note: moodNote.trim() || undefined,
        sources_override: sources || undefined,
      })
      setResult(resp)
    } catch (e: any) {
      notify(e.message || '推荐失败', true)
    } finally {
      setLoading(false)
    }
  }

  const addAsTodo = async (opt: WhatNowOption, idx: number) => {
    setAddingIdx(idx)
    try {
      if (opt.todo_id) {
        await todoApi.toggle(opt.todo_id, true)
        notify(`已完成「${opt.title}」`)
      } else {
        const targets = resolveItemTargets(opt)
          .filter((t) => t.kind !== 'todo')
          .map(({ kind, id, label, meta }) => ({ kind, id, label, meta }))
        const noteTarget = targets.find((t) => t.kind === 'note' || t.kind === 'weekly')
        const projectTarget = targets.find((t) => t.kind === 'project')
        await todoApi.create({
          list_id: '',
          title: opt.title,
          description: [opt.first_step ? `第一步：${opt.first_step}` : '', opt.reason ? `理由：${opt.reason}` : ''].filter(Boolean).join('\n'),
          priority: idx === 0 ? 2 : 1,
          tags: [],
          due_at: startOfDay(new Date()).toISOString(),
          all_day: true,
          remind_minutes: -1,
          repeat: 'none',
          repeat_until: null,
          note_id: noteTarget?.id || '',
          project_id: projectTarget?.id || '',
          goal_id: opt.goal_id || '',
          targets,
        })
        notify(`已加入今日待办「${opt.title}」`)
      }
      onTodoAdded?.()
    } catch (e: any) {
      notify(e.message || '操作失败', true)
    } finally {
      setAddingIdx(null)
    }
  }

  const openOption = (opt: WhatNowOption) => {
    openPlanItem(opt)
      .then(() => onClose())
      .catch((e: any) => notify(e?.message || '打开失败', true))
  }

  const toggleSource = (k: keyof PlannerSources) => {
    setSources((prev) => (prev ? { ...prev, [k]: !prev[k] } : prev))
  }

  return (
    <Dialog open onClose={onClose} title="我现在该干嘛？" wide>
      <div className="space-y-4">
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div>
            <div className="mb-1.5 text-[12px] font-medium text-muted">现在可用时间</div>
            <div className="flex flex-wrap gap-1.5">
              {MINUTES_PRESETS.map((m) => (
                <button
                  key={m}
                  type="button"
                  onClick={() => setMinutes(m)}
                  className={`rounded-lg border px-2.5 py-1.5 text-[12.5px] transition-colors ${
                    minutes === m
                      ? 'border-primary bg-primary-soft font-medium text-primary-ink'
                      : 'border-hairline bg-surface text-body hover:bg-surface-strong'
                  }`}
                >
                  {m} 分钟
                </button>
              ))}
            </div>
          </div>
          <div>
            <div className="mb-1.5 text-[12px] font-medium text-muted">当前精力状态</div>
            <div className="flex flex-wrap gap-1.5">
              {ENERGY_OPTIONS.map((opt) => (
                <button
                  key={opt.id}
                  type="button"
                  onClick={() => setEnergy(opt.id)}
                  title={opt.hint}
                  className={`rounded-lg border px-2.5 py-1.5 text-[12.5px] transition-colors ${
                    energy === opt.id
                      ? 'border-primary bg-primary-soft font-medium text-primary-ink'
                      : 'border-hairline bg-surface text-body hover:bg-surface-strong'
                  }`}
                >
                  {opt.label}
                </button>
              ))}
            </div>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <input
            type="text"
            className="ui-input min-w-0 flex-1 text-[13px]"
            placeholder="补充一句话（可选，如：刚开完会想做点轻松的 / 想推进 Go 项目）"
            value={moodNote}
            onChange={(e) => setMoodNote(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !loading) void run()
            }}
          />
          <button type="button" className="ui-btn ui-btn-primary shrink-0" disabled={loading} onClick={() => void run()}>
            {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
            {result ? '换个建议' : '立即推荐'}
          </button>
        </div>

        {sources && (
          <div>
            <button
              type="button"
              onClick={() => setShowSources((v) => !v)}
              className="text-[12px] text-muted hover:text-ink"
            >
              {showSources ? '▾ 收起本次数据源范围' : '▸ 临时调整本次参考的数据源'}
            </button>
            {showSources && (
              <div className="mt-2 flex flex-wrap gap-1.5 rounded-lg border border-hairline-soft bg-surface p-2.5">
                {PLANNER_SOURCE_META.map((m) => {
                  const featureOn = settingsResp ? settingsResp.enabled_features[m.key] !== false : true
                  const active = featureOn && sources[m.key]
                  return (
                    <button
                      key={m.key}
                      type="button"
                      disabled={!featureOn}
                      onClick={() => toggleSource(m.key)}
                      className={`rounded-full border px-2.5 py-0.5 text-[11.5px] transition-colors ${
                        !featureOn
                          ? 'cursor-not-allowed border-hairline-soft bg-surface-sunken text-muted-soft opacity-50'
                          : active
                            ? 'border-primary/40 bg-primary-soft font-medium text-primary-ink'
                            : 'border-hairline bg-canvas text-muted hover:text-ink'
                      }`}
                    >
                      {m.shortLabel}
                    </button>
                  )
                })}
              </div>
            )}
          </div>
        )}

        {result && (
          <div className="space-y-3 pt-1">
            {/* Primary recommendation */}
            <div className="rounded-xl border border-primary/35 bg-primary-soft/40 p-4">
              <div className="flex items-start justify-between gap-3">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2 text-[11.5px] font-medium text-primary-ink">
                    <span className="inline-flex items-center gap-1 rounded-full bg-primary/15 px-2 py-0.5">
                      <Zap className="h-3 w-3" /> 最佳下一步
                    </span>
                    <span className="inline-flex items-center gap-1 text-muted">
                      <Clock className="h-3 w-3" /> 约 {result.primary.est_minutes} 分钟
                    </span>
                    {result.primary.goal_title && (
                      <span className="inline-flex items-center gap-1 rounded-full bg-canvas/80 px-2 py-0.5 text-body">
                        <Compass className="h-3 w-3 text-primary" /> {result.primary.goal_title}
                      </span>
                    )}
                  </div>
                  <div className="mt-2">
                    {planItemHasTarget(result.primary) ? (
                      <button
                        type="button"
                        onClick={() => openOption(result.primary)}
                        className="group inline-flex items-center gap-1 text-left text-[15px] font-semibold text-ink hover:text-primary hover:underline"
                      >
                        <span>{result.primary.title}</span>
                        <ArrowUpRight className="h-3.5 w-3.5 shrink-0 opacity-70" />
                      </button>
                    ) : (
                      <div className="text-[15px] font-semibold text-ink">{result.primary.title}</div>
                    )}
                  </div>
                  {resolveItemTargets(result.primary).length > 0 && (
                    <PlanTargetChips
                      targets={resolveItemTargets(result.primary)}
                      className="mt-2"
                      onOpened={onClose}
                      onError={(e) => notify(e.message || '打开失败', true)}
                    />
                  )}
                  {result.primary.first_step && (
                    <div className="mt-1.5 rounded-lg bg-canvas/80 px-3 py-2 text-[12.5px] text-body">
                      <span className="font-medium text-ink">2 分钟起步：</span>
                      {result.primary.first_step}
                    </div>
                  )}
                  {result.primary.reason && <p className="mt-1.5 text-[12px] text-muted">{result.primary.reason}</p>}
                </div>
                <button
                  type="button"
                  disabled={addingIdx === 0}
                  onClick={() => void addAsTodo(result.primary, 0)}
                  className="ui-btn ui-btn-primary h-8 shrink-0 px-2.5 text-[12px]"
                >
                  {addingIdx === 0 ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : result.primary.todo_id ? (
                    <Check className="h-3.5 w-3.5" />
                  ) : (
                    <Plus className="h-3.5 w-3.5" />
                  )}
                  {result.primary.todo_id ? '标记完成' : '加入今日待办'}
                </button>
              </div>
            </div>

            {/* Alternatives */}
            {result.alternatives.length > 0 && (
              <div className="space-y-2">
                <div className="text-[11.5px] font-medium text-muted">备选建议</div>
                {result.alternatives.map((alt, i) => {
                  const altTargets = resolveItemTargets(alt)
                  const altOpenable = planItemHasTarget(alt)
                  return (
                    <div key={i} className="flex items-start justify-between gap-3 rounded-lg border border-hairline bg-canvas p-3">
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-2">
                          {altOpenable ? (
                            <button
                              type="button"
                              onClick={() => openOption(alt)}
                              className="inline-flex items-center gap-1 text-left text-[13px] font-medium text-ink hover:text-primary hover:underline"
                            >
                              <span>{alt.title}</span>
                              <ArrowUpRight className="h-3 w-3 shrink-0 opacity-70" />
                            </button>
                          ) : (
                            <span className="text-[13px] font-medium text-ink">{alt.title}</span>
                          )}
                          <span className="font-mono text-[11px] text-muted">{alt.est_minutes}m</span>
                          {alt.goal_title && <span className="rounded bg-surface-sunken px-1.5 py-0.5 text-[11px] text-muted">{alt.goal_title}</span>}
                        </div>
                        {altTargets.length > 0 && (
                          <PlanTargetChips
                            targets={altTargets}
                            compact
                            className="mt-1.5"
                            onOpened={onClose}
                            onError={(e) => notify(e.message || '打开失败', true)}
                          />
                        )}
                        {alt.first_step && <p className="mt-1 text-[12px] text-body">起步：{alt.first_step}</p>}
                        {alt.reason && <p className="mt-0.5 text-[11.5px] text-muted">{alt.reason}</p>}
                      </div>
                      <button
                        type="button"
                        disabled={addingIdx === i + 1}
                        onClick={() => void addAsTodo(alt, i + 1)}
                        className="ui-btn h-7 shrink-0 px-2 text-[11.5px]"
                      >
                        {addingIdx === i + 1 ? <Loader2 className="h-3 w-3 animate-spin" /> : alt.todo_id ? '完成' : '加入待办'}
                      </button>
                    </div>
                  )
                })}
              </div>
            )}

            <div className="flex items-center justify-between text-[11px] text-muted-soft">
              <span>已参考数据源：{result.sources_used.length > 0 ? result.sources_used.join(' · ') : '无'}</span>
              <span>{result.model === 'rule-fallback' ? '本地规则推荐' : `模型：${result.model}`}</span>
            </div>
          </div>
        )}
      </div>
    </Dialog>
  )
}
