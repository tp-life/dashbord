import { useCallback, useEffect, useState } from 'react'
import { Brain, CheckCircle2, ChevronLeft, ChevronRight, FileText, Loader2, Plus, ShieldAlert, ShieldCheck, Trash2 } from 'lucide-react'
import { Pill } from '@workbench/ui'
import { useShell } from './runtime'
import {
  v2Api,
  type DailyReviewMetrics,
  type DailyReviewRecord,
  type MemoryEntry,
  type ScheduleTodo,
  type SourceGrant,
} from './api'
import { addDays, toDateInput } from './dates'

const MEMORY_CAT_LABEL: Record<MemoryEntry['category'], string> = {
  fixed_pref: '固定偏好',
  long_term: '长期方向',
  habit_pattern: '行为规律',
  recent_context: '近期上下文',
  temp_state: '临时状态',
}

const GRANT_LEVEL_LABEL: Record<SourceGrant['level'], string> = {
  disabled: '禁用',
  local_only: '仅本地规则',
  summary_only: '仅允许摘要',
  full_content: '允许指定正文',
  ask_each_time: '每次预览确认',
}

/**
 * 复盘、记忆中心与数据源分级授权页（Phase 6：Q25–Q27 / Q31–Q33 / Q61）。
 * 严禁展示实测工时、耗时偏差或由日历反推工作时长（遵守 Q5 C）。
 */
export function ReviewView({
  active,
  initialDate,
  onChanged,
}: {
  active: boolean
  initialDate?: string
  onChanged: () => void
}) {
  const { notify, confirm } = useShell()
  const [subTab, setSubTab] = useState<'daily' | 'memory' | 'grants'>('daily')
  const [dateKey, setDateKey] = useState(() => initialDate || toDateInput(new Date()))
  const [metrics, setMetrics] = useState<DailyReviewMetrics | null>(null)
  const [completed, setCompleted] = useState<{ task_id: string; title: string; completed_at: string }[]>([])
  const [unfinished, setUnfinished] = useState<ScheduleTodo[]>([])
  const [topAch, setTopAch] = useState('')
  const [factors, setFactors] = useState('')
  const [reflection, setReflection] = useState('')
  const [tomorrowFocus, setTomorrowFocus] = useState('')
  const [reviewStatus, setReviewStatus] = useState<DailyReviewRecord['status']>('draft')
  const [saving, setSaving] = useState(false)

  // Memory Center
  const [memories, setMemories] = useState<MemoryEntry[]>([])
  const [newMemContent, setNewMemContent] = useState('')
  const [newMemCat, setNewMemCat] = useState<MemoryEntry['category']>('fixed_pref')

  // Source Grants
  const [grants, setGrants] = useState<SourceGrant[]>([])

  const loadDaily = useCallback(async () => {
    try {
      const res = await v2Api.getReview(dateKey)
      setMetrics(res.metrics)
      setCompleted(res.completed || [])
      setUnfinished(res.unfinished || [])
      const rv = res.review
      setTopAch(rv?.top_achievement || '')
      setFactors((rv?.impact_factors || []).join('、'))
      setReflection(rv?.reflection || '')
      setTomorrowFocus((rv?.tomorrow_focus || []).join('\n'))
      setReviewStatus(rv?.status || 'draft')
    } catch {
      // ignore
    }
  }, [dateKey])

  const loadMemory = useCallback(async () => {
    try {
      setMemories(await v2Api.listMemoryEntries())
    } catch {
      // ignore
    }
  }, [])

  const loadGrants = useCallback(async () => {
    try {
      setGrants(await v2Api.getSourceGrants())
    } catch {
      // ignore
    }
  }, [])

  useEffect(() => {
    if (!active) return
    if (subTab === 'daily') void loadDaily()
    else if (subTab === 'memory') void loadMemory()
    else void loadGrants()
  }, [active, subTab, loadDaily, loadMemory, loadGrants])

  const saveReview = async (status: 'completed' | 'skipped', exportToNote = false) => {
    setSaving(true)
    try {
      const res = await v2Api.saveReview(dateKey, {
        status,
        top_achievement: topAch,
        impact_factors: factors.split(/[、,，\n]/).map((s) => s.trim()).filter(Boolean),
        reflection,
        tomorrow_focus: tomorrowFocus.split('\n').map((s) => s.trim()).filter(Boolean),
        export_to_note: exportToNote,
      })
      setReviewStatus(res.review.status)
      notify(res.note_warning ? `复盘已保存（${res.note_warning}）` : exportToNote ? '复盘已保存并转存到笔记' : status === 'skipped' ? '已标记跳过今日复盘' : '今日复盘已保存')
      onChanged()
    } catch (e: any) {
      notify('保存复盘失败：' + e.message, true)
    } finally {
      setSaving(false)
    }
  }

  const handleCarryover = async (todoId: string, action: 'continue_tomorrow' | 'move_to_pool' | 'set_waiting' | 'abandon') => {
    try {
      await v2Api.carryover([{ todo_id: todoId, action }])
      notify('已更新未完成项去向（未改动原截止时间）')
      void loadDaily()
      onChanged()
    } catch (e: any) {
      notify(e.message || '结转失败', true)
    }
  }

  const addMemory = async () => {
    if (!newMemContent.trim()) return
    try {
      await v2Api.createMemoryEntry({ category: newMemCat, content: newMemContent.trim(), source: 'user', pinned: newMemCat === 'fixed_pref' })
      setNewMemContent('')
      notify('已新增记忆条目')
      void loadMemory()
    } catch (e: any) {
      notify(e.message || '保存失败', true)
    }
  }

  const updateGrantLevel = async (source: string, level: SourceGrant['level']) => {
    const next = grants.map((g) => (g.source === source ? { ...g, level } : g))
    try {
      setGrants(await v2Api.saveSourceGrants(next))
      notify(`已更新 ${source} 授权为「${GRANT_LEVEL_LABEL[level]}」`)
    } catch (e: any) {
      notify(e.message || '保存授权失败', true)
    }
  }

  const revokeSource = (source: string) => {
    confirm({
      title: `撤回数据源「${source}」的 AI 授权？`,
      description: '将立即停止读取并清理该来源派生的记忆与摘要，标记混合画像待重建。已送达外部模型的历史请求无法由本地撤销。',
      confirmLabel: '确认撤回',
      danger: true,
      onConfirm: async () => {
        try {
          const res = await v2Api.revokeSourceGrant(source)
          notify(`已撤回 ${source} 授权（清理记忆 ${res.removed_memory} 条、摘要 ${res.removed_digests} 条）`)
          void loadGrants()
        } catch (e: any) {
          notify(e.message || '撤回失败', true)
        }
      },
    })
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-1.5">
        <button type="button" onClick={() => setSubTab('daily')} className={`ui-btn ui-btn-sm ${subTab === 'daily' ? 'ui-btn-primary' : ''}`}>
          <FileText className="h-3.5 w-3.5" /> 每日收工复盘
        </button>
        <button type="button" onClick={() => setSubTab('memory')} className={`ui-btn ui-btn-sm ${subTab === 'memory' ? 'ui-btn-primary' : ''}`}>
          <Brain className="h-3.5 w-3.5" /> 规划记忆中心
        </button>
        <button type="button" onClick={() => setSubTab('grants')} className={`ui-btn ui-btn-sm ${subTab === 'grants' ? 'ui-btn-primary' : ''}`}>
          <ShieldCheck className="h-3.5 w-3.5" /> 数据源分级授权
        </button>
      </div>

      {subTab === 'daily' && (
        <div className="space-y-4">
          <div className="ui-card flex flex-wrap items-center justify-between gap-2 p-3">
            <div className="flex items-center gap-2">
              <button type="button" className="ui-icon-btn h-8 w-8" onClick={() => setDateKey(toDateInput(addDays(new Date(`${dateKey}T00:00:00`), -1)))}>
                <ChevronLeft className="h-4 w-4" />
              </button>
              <span className="font-mono text-[14px] font-semibold tabular-nums text-ink">{dateKey}</span>
              <button type="button" className="ui-icon-btn h-8 w-8" onClick={() => setDateKey(toDateInput(addDays(new Date(`${dateKey}T00:00:00`), 1)))}>
                <ChevronRight className="h-4 w-4" />
              </button>
              <Pill tone={reviewStatus === 'completed' ? 'ok' : 'info'} label={reviewStatus === 'completed' ? '已完成复盘' : reviewStatus === 'skipped' ? '已跳过' : '草稿'} />
            </div>
            <div className="flex items-center gap-2">
              <button type="button" className="ui-btn ui-btn-sm" disabled={saving} onClick={() => void saveReview('skipped', false)}>
                跳过今日
              </button>
              <button type="button" className="ui-btn ui-btn-sm" disabled={saving} onClick={() => void saveReview('completed', true)}>
                保存并转存笔记
              </button>
              <button type="button" className="ui-btn ui-btn-sm ui-btn-primary" disabled={saving} onClick={() => void saveReview('completed', false)}>
                {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                保存复盘
              </button>
            </div>
          </div>

          {/* 复盘核对指标（严格区分无基线状态，不推断实测工时） */}
          {metrics && (
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              <div className="ui-card p-3">
                <div className="text-[11.5px] text-muted">原计划完成率</div>
                <div className="mt-1 font-mono text-[18px] font-semibold text-ink">
                  {metrics.has_baseline && metrics.baseline_completion_rate != null
                    ? `${Math.round(metrics.baseline_completion_rate * 100)}% (${metrics.baseline_done}/${metrics.baseline_total})`
                    : '未确认初始计划'}
                </div>
              </div>
              <div className="ui-card p-3">
                <div className="text-[11.5px] text-muted">今日重点</div>
                <div className="mt-1 font-mono text-[18px] font-semibold text-ink">
                  {metrics.focus_total > 0 ? `${metrics.focus_done}/${metrics.focus_total}` : '—'}
                </div>
              </div>
              <div className="ui-card p-3">
                <div className="text-[11.5px] text-muted">当日完成成果</div>
                <div className="mt-1 font-mono text-[18px] font-semibold text-ink">
                  {metrics.total_completed_outcomes} 项
                  {metrics.ad_hoc_completed_outcomes > 0 && <span className="ml-1 text-[12px] font-normal text-muted">（含临时 {metrics.ad_hoc_completed_outcomes}）</span>}
                </div>
              </div>
              <div className="ui-card p-3">
                <div className="text-[11.5px] text-muted">日历计划预留（并集）</div>
                <div className="mt-1 font-mono text-[18px] font-semibold text-ink">{metrics.planned_union_minutes} 分钟</div>
              </div>
            </div>
          )}

          {/* 未完成事项集中处理（Q19：不自动改截止） */}
          {unfinished.length > 0 && (
            <section className="ui-card p-3.5 space-y-2">
              <h3 className="text-[13.5px] font-semibold text-ink">未完成事项处理（{unfinished.length}）</h3>
              <div className="divide-y divide-hairline-soft">
                {unfinished.map((td) => (
                  <div key={td.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
                    <span className="text-[13px] text-ink">{td.title}</span>
                    <div className="flex flex-wrap gap-1">
                      <button type="button" className="ui-btn ui-btn-sm h-6 px-2 text-[11px]" onClick={() => void handleCarryover(td.id, 'continue_tomorrow')}>
                        明天继续
                      </button>
                      <button type="button" className="ui-btn ui-btn-sm h-6 px-2 text-[11px]" onClick={() => void handleCarryover(td.id, 'move_to_pool')}>
                        退回待办池
                      </button>
                      <button type="button" className="ui-btn ui-btn-sm h-6 px-2 text-[11px]" onClick={() => void handleCarryover(td.id, 'set_waiting')}>
                        等待中
                      </button>
                      <button type="button" className="ui-btn ui-btn-sm h-6 px-2 text-[11px] hover:text-tone-error" onClick={() => void handleCarryover(td.id, 'abandon')}>
                        放弃
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            </section>
          )}

          {/* 反思记录表单 */}
          <section className="ui-card p-4 space-y-3">
            <div>
              <label className="mb-1 block text-[12px] font-medium text-muted">今日最有价值的成果</label>
              <input value={topAch} onChange={(e) => setTopAch(e.target.value)} placeholder="今天推进最关键的一件事是…" className="ui-input" />
            </div>
            <div>
              <label className="mb-1 block text-[12px] font-medium text-muted">影响计划的因素（顿号或逗号分隔）</label>
              <input value={factors} onChange={(e) => setFactors(e.target.value)} placeholder="例如：临时会议、外部依赖阻塞、估时偏短" className="ui-input" />
            </div>
            <div>
              <label className="mb-1 block text-[12px] font-medium text-muted">收工反思</label>
              <textarea rows={3} value={reflection} onChange={(e) => setReflection(e.target.value)} placeholder="记录今天的观察与明天的微调思路…" className="ui-textarea" />
            </div>
            <div>
              <label className="mb-1 block text-[12px] font-medium text-muted">明日重点（每行一项）</label>
              <textarea rows={2} value={tomorrowFocus} onChange={(e) => setTomorrowFocus(e.target.value)} placeholder="明天优先推进的 1–3 件事" className="ui-textarea" />
            </div>
            {completed.length > 0 && (
              <div className="border-t border-hairline-soft pt-2.5 text-[12px] text-muted">
                今日已完成：{completed.map((c) => c.title).join(' · ')}
              </div>
            )}
          </section>
        </div>
      )}

      {subTab === 'memory' && (
        <div className="space-y-4">
          <div className="ui-card flex flex-wrap items-center gap-2 p-3">
            <select value={newMemCat} onChange={(e) => setNewMemCat(e.target.value as any)} className="ui-select-sm w-auto">
              {(Object.keys(MEMORY_CAT_LABEL) as MemoryEntry['category'][]).map((k) => (
                <option key={k} value={k}>
                  {MEMORY_CAT_LABEL[k]}
                </option>
              ))}
            </select>
            <input
              value={newMemContent}
              onChange={(e) => setNewMemContent(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && void addMemory()}
              placeholder="新增固定偏好或长期方向（例如：上午 9–11 点保留整块深度工作）…"
              className="ui-input min-w-[240px] flex-1"
            />
            <button type="button" className="ui-btn ui-btn-primary ui-btn-sm" onClick={() => void addMemory()}>
              <Plus className="h-3.5 w-3.5" /> 添加记忆
            </button>
          </div>

          <div className="ui-card divide-y divide-hairline-soft p-2">
            {memories.length === 0 ? (
              <div className="p-4 text-center text-[13px] text-muted">暂无规划记忆条目。用户的明确偏好始终优先于自动建议。</div>
            ) : (
              memories.map((m) => (
                <div key={m.id} className="flex items-center justify-between gap-3 px-2 py-2.5">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <Pill tone="info" label={MEMORY_CAT_LABEL[m.category] || m.category} />
                      <span className="text-[11px] text-muted">来源：{m.source}</span>
                      {m.no_learn && <Pill tone="warn" label="禁止继续学习" />}
                    </div>
                    <div className="mt-1 text-[13px] text-ink">{m.content}</div>
                  </div>
                  <div className="flex items-center gap-1">
                    <button
                      type="button"
                      className="ui-btn ui-btn-sm h-7 text-[11.5px]"
                      onClick={async () => {
                        await v2Api.updateMemoryEntry(m.id, { no_learn: !m.no_learn })
                        void loadMemory()
                      }}
                    >
                      {m.no_learn ? '允许学习' : '禁止学习'}
                    </button>
                    <button
                      type="button"
                      className="ui-icon-btn h-7 w-7 hover:text-tone-error"
                      onClick={async () => {
                        await v2Api.deleteMemoryEntry(m.id)
                        notify('已删除记忆条目')
                        void loadMemory()
                      }}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              ))
            )}
          </div>
        </div>
      )}

      {subTab === 'grants' && (
        <div className="ui-card divide-y divide-hairline-soft p-2">
          <div className="flex items-center gap-2 px-2 py-2 text-[12px] text-muted">
            <ShieldAlert className="h-4 w-4 text-tone-warn" />
            最小授权原则：默认不向外部模型发送笔记正文或加锁内容；撤回授权会立即停止读取并清理派生摘要与记忆。
          </div>
          {grants.map((g) => (
            <div key={g.source} className="flex flex-wrap items-center justify-between gap-2 px-2 py-2.5">
              <div className="flex items-center gap-2">
                <CheckCircle2 className={`h-4 w-4 ${g.level === 'disabled' ? 'text-muted-soft' : 'text-tone-ok'}`} />
                <span className="font-medium text-[13px] text-ink">{g.source}</span>
                <span className="font-mono text-[11px] text-muted">v{g.grant_version}</span>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <select
                  value={g.level}
                  onChange={(e) => void updateGrantLevel(g.source, e.target.value as SourceGrant['level'])}
                  className="ui-select-sm w-auto"
                >
                  {(Object.keys(GRANT_LEVEL_LABEL) as SourceGrant['level'][]).map((lv) => (
                    <option key={lv} value={lv}>
                      {GRANT_LEVEL_LABEL[lv]}
                    </option>
                  ))}
                </select>
                {g.level !== 'disabled' && (
                  <button type="button" className="ui-btn ui-btn-sm hover:text-tone-error" onClick={() => revokeSource(g.source)}>
                    撤回并清理派生
                  </button>
                )}
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
