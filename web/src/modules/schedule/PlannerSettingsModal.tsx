import { useCallback, useEffect, useState } from 'react'
import { AlertTriangle, Brain, Database, KeyRound, Loader2, RefreshCw, Save, Sliders, Sparkles } from 'lucide-react'
import { emitSettingsChanged, moduleSettingsTab, useShell } from '../../shell/context'
import { Field, SettingRow, Switch } from '../../ui/forms'
import { Notice, Segmented } from '../../ui/kit'
import {
  PLANNER_SOURCE_META,
  plannerApi,
  type MemoryStatus,
  type PlannerLocal,
  type PlannerSettings,
  type PlannerSettingsResponse,
  type PlannerSources,
} from './api'

type TabKey = 'sources' | 'rhythm' | 'memory' | 'profile'

/** Refresh callback of the view that last asked for these settings (see PlannerSettingsModal). */
let plannerSavedHook: (() => void) | undefined

/**
 * Kept for callers that still open the planner settings as a modal: it now opens 设置 › 日程 in the
 * settings center instead and closes at once; `onSaved` still runs after the next save there.
 */
export function PlannerSettingsModal({ onClose, onSaved }: { onClose: () => void; onSaved?: () => void }) {
  const { openPanelSettings } = useShell()
  useEffect(() => {
    plannerSavedHook = onSaved
    openPanelSettings(moduleSettingsTab('schedule'))
    onClose()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  return null
}

/** 每日规划与 AI 记忆 settings, shown in 设置 › 日程. */
export function PlannerSettingsForm() {
  const { notify } = useShell()
  const [tab, setTab] = useState<TabKey>('sources')
  const [resp, setResp] = useState<PlannerSettingsResponse | null>(null)
  const [cfg, setCfg] = useState<PlannerSettings | null>(null)
  const [local, setLocal] = useState<PlannerLocal | null>(null)
  const [notePw, setNotePw] = useState('')
  const [clearPw, setClearPw] = useState(false)
  const [saving, setSaving] = useState(false)

  const [memory, setMemory] = useState<MemoryStatus | null>(null)
  const [profileDraft, setProfileDraft] = useState('')
  const [digesting, setDigesting] = useState<'recent' | 'backfill' | null>(null)
  const [rebuilding, setRebuilding] = useState(false)
  const [savingProfile, setSavingProfile] = useState(false)

  const loadAll = useCallback(async () => {
    try {
      const [s, m] = await Promise.all([plannerApi.getSettings(), plannerApi.getMemory()])
      setResp(s)
      setCfg(s.settings)
      setLocal(s.local)
      setMemory(m)
      setProfileDraft(m.profile.content || '')
    } catch (e: any) {
      notify(e.message || '加载规划设置失败', true)
    }
  }, [notify])

  useEffect(() => {
    void loadAll()
  }, [loadAll])

  const saveSettings = async () => {
    if (!cfg || !local) return
    setSaving(true)
    try {
      const payload: PlannerSettings = { ...cfg }
      if (notePw.trim()) {
        payload.note_unlock_password = notePw
      }
      const res = await plannerApi.saveSettings({
        settings: payload,
        clear_note_password: clearPw,
        auto_gen_on_this_device: local.auto_gen_on_this_device,
      })
      setCfg(res.settings)
      setLocal(res.local)
      setNotePw('')
      setClearPw(false)
      notify('每日规划设置已保存')
      emitSettingsChanged(moduleSettingsTab('schedule'))
      plannerSavedHook?.()
    } catch (e: any) {
      notify(e.message || '保存失败', true)
    } finally {
      setSaving(false)
    }
  }

  const runDigest = async (mode: 'recent' | 'backfill') => {
    setDigesting(mode)
    try {
      const r = await plannerApi.runDigest(mode)
      setMemory(r.memory)
      setProfileDraft(r.memory.profile.content || '')
      notify(
        `本次消化 ${r.result.digested} 篇（未变更跳过 ${r.result.skipped_unchanged}，排除 ${r.result.skipped_excluded}` +
          (r.result.locked_decrypted ? `，解密加密笔记 ${r.result.locked_decrypted}` : '') +
          (r.result.remaining ? `，剩余 ${r.result.remaining} 篇待分批消化` : '') +
          '）',
      )
    } catch (e: any) {
      notify(e.message || '笔记消化失败', true)
    } finally {
      setDigesting(null)
    }
  }

  const rebuildProfile = async () => {
    setRebuilding(true)
    try {
      const p = await plannerApi.rebuildProfile()
      setProfileDraft(p.content || '')
      setMemory((prev) => (prev ? { ...prev, profile: p } : prev))
      notify('已根据当前未排除的笔记摘要重整个人画像')
    } catch (e: any) {
      notify(e.message || '重整画像失败', true)
    } finally {
      setRebuilding(false)
    }
  }

  const saveProfile = async () => {
    setSavingProfile(true)
    try {
      const p = await plannerApi.saveProfile(profileDraft)
      setMemory((prev) => (prev ? { ...prev, profile: p } : prev))
      notify('个人日常画像已保存')
    } catch (e: any) {
      notify(e.message || '保存画像失败', true)
    } finally {
      setSavingProfile(false)
    }
  }

  const toggleSource = (k: keyof PlannerSources) => {
    setCfg((prev) => (prev ? { ...prev, sources: { ...prev.sources, [k]: !prev.sources[k] } } : prev))
  }

  const setAllSources = (val: boolean) => {
    setCfg((prev) => {
      if (!prev) return prev
      const next = { ...prev.sources }
      for (const m of PLANNER_SOURCE_META) next[m.key] = val
      return { ...prev, sources: next }
    })
  }

  return (
    <div>
      {!cfg || !local || !resp ? (
        <div className="flex items-center justify-center py-12 text-muted">
          <Loader2 className="h-5 w-5 animate-spin" />
        </div>
      ) : (
        <div className="space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Segmented
              value={tab}
              onChange={(v) => setTab(v as TabKey)}
              options={[
                { value: 'sources', label: '数据源' },
                { value: 'rhythm', label: '节奏与定时' },
                { value: 'memory', label: '笔记记忆与加密' },
                { value: 'profile', label: '个人画像' },
              ]}
            />
            {!resp.ai_configured && (
              <span className="inline-flex items-center gap-1 rounded-full bg-tone-warn-soft px-2.5 py-0.5 text-[11.5px] text-tone-warn">
                <AlertTriangle className="h-3 w-3" /> 未配置 AI（使用本地规则降级）
              </span>
            )}
          </div>

          {tab === 'sources' && (
            <div className="space-y-3">
              <div className="flex items-center justify-between">
                <p className="text-[12.5px] text-muted">勾选的数据源会参与「今日规划」与「我现在该干嘛？」；关闭「笔记」时同步暂停后台笔记消化。</p>
                <div className="flex shrink-0 gap-1.5">
                  <button type="button" className="ui-btn h-7 px-2 text-[11.5px]" onClick={() => setAllSources(true)}>
                    全选
                  </button>
                  <button type="button" className="ui-btn ui-btn-ghost h-7 px-2 text-[11.5px]" onClick={() => setAllSources(false)}>
                    全不选
                  </button>
                </div>
              </div>
              <div className="divide-y divide-hairline-soft rounded-xl border border-hairline bg-canvas">
                {PLANNER_SOURCE_META.map((m) => {
                  const featureEnabled = resp.enabled_features[m.key] !== false
                  return (
                    <div key={m.key} className="flex items-center justify-between gap-3 px-3.5 py-2.5">
                      <div className="min-w-0">
                        <div className="flex items-center gap-2 text-[13px] font-medium text-ink">
                          <Database className="h-3.5 w-3.5 text-muted" />
                          <span>{m.label}</span>
                          {!featureEnabled && <span className="rounded bg-surface-sunken px-1.5 py-0.5 text-[10.5px] text-muted">模块未启用</span>}
                        </div>
                        <p className="mt-0.5 text-[12px] text-muted">{m.desc}</p>
                      </div>
                      <Switch label={m.label} checked={featureEnabled && cfg.sources[m.key]} disabled={!featureEnabled} onChange={() => toggleSource(m.key)} />
                    </div>
                  )
                })}
              </div>
            </div>
          )}

          {tab === 'rhythm' && (
            <div className="space-y-3 rounded-xl border border-hairline bg-canvas p-4">
              <SettingRow
                title="早间自动生成今日规划"
                description="到达设定时间后，自动结合目标与配置数据源生成今日聚焦清单（多端同步此开关与时间）"
              >
                <Switch label="早间自动生成今日规划" checked={cfg.auto_daily_enabled} onChange={(v) => setCfg({ ...cfg, auto_daily_enabled: v })} />
              </SettingRow>
              {cfg.auto_daily_enabled && (
                <div className="grid grid-cols-2 gap-3 pt-1">
                  <Field label="早间触发时间（小时:分钟）">
                    <div className="flex items-center gap-2">
                      <input
                        type="number"
                        min={0}
                        max={23}
                        className="ui-input w-20 font-mono"
                        value={cfg.auto_daily_hour}
                        onChange={(e) => setCfg({ ...cfg, auto_daily_hour: Number(e.target.value) })}
                      />
                      <span className="text-muted">:</span>
                      <input
                        type="number"
                        min={0}
                        max={59}
                        className="ui-input w-20 font-mono"
                        value={cfg.auto_daily_minute}
                        onChange={(e) => setCfg({ ...cfg, auto_daily_minute: Number(e.target.value) })}
                      />
                    </div>
                  </Field>
                  <SettingRow
                    title="由本机执行定时生成"
                    description="仅保存在本机（不同步），避免多设备重复调 AI"
                  >
                    <Switch label="由本机执行定时生成" checked={local.auto_gen_on_this_device} onChange={(v) => setLocal({ ...local, auto_gen_on_this_device: v })} />
                  </SettingRow>
                </div>
              )}
              <div className="grid grid-cols-1 gap-3 border-t border-hairline-soft pt-3 sm:grid-cols-3">
                <Field label="每日聚焦任务上限（1~8）">
                  <input
                    type="number"
                    min={1}
                    max={8}
                    className="ui-input font-mono"
                    value={cfg.max_daily_focus}
                    onChange={(e) => setCfg({ ...cfg, max_daily_focus: Number(e.target.value) })}
                  />
                </Field>
                <Field label="工作日专注预算（小时）">
                  <input
                    type="number"
                    min={0.5}
                    max={16}
                    step={0.5}
                    className="ui-input font-mono"
                    value={cfg.workday_hours}
                    onChange={(e) => setCfg({ ...cfg, workday_hours: Number(e.target.value) })}
                  />
                </Field>
                <Field label="周末专注预算（小时）">
                  <input
                    type="number"
                    min={0.5}
                    max={16}
                    step={0.5}
                    className="ui-input font-mono"
                    value={cfg.weekend_hours}
                    onChange={(e) => setCfg({ ...cfg, weekend_hours: Number(e.target.value) })}
                  />
                </Field>
              </div>
            </div>
          )}

          {tab === 'memory' && (
            <div className="space-y-4">
              {memory && (
                <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
                  <div className="rounded-lg border border-hairline bg-surface p-3">
                    <div className="text-[11px] text-muted">已消化（未改 0 Token）</div>
                    <div className="mt-1 font-mono text-lg font-semibold text-tone-ok">
                      {memory.digested_notes} <span className="text-[12px] font-normal text-muted">/ {memory.total_active_notes - memory.excluded_notes}</span>
                    </div>
                  </div>
                  <div className="rounded-lg border border-hairline bg-surface p-3">
                    <div className="text-[11px] text-muted">近 {cfg.note_digest_recent_days} 天待消化</div>
                    <div className="mt-1 font-mono text-lg font-semibold text-ink">{memory.pending_recent}</div>
                  </div>
                  <div className="rounded-lg border border-hairline bg-surface p-3">
                    <div className="text-[11px] text-muted">更早历史待回溯</div>
                    <div className="mt-1 font-mono text-lg font-semibold text-ink">{memory.pending_older}</div>
                  </div>
                  <div className="rounded-lg border border-hairline bg-surface p-3">
                    <div className="text-[11px] text-muted">已排除 / 加密笔记</div>
                    <div className="mt-1 font-mono text-lg font-semibold text-muted">
                      {memory.excluded_notes} / {memory.locked_notes}
                    </div>
                  </div>
                </div>
              )}

              <div className="space-y-3 rounded-xl border border-hairline bg-canvas p-4">
                <div className="flex items-center gap-2 text-[13px] font-medium text-ink">
                  <KeyRound className="h-4 w-4 text-primary" />
                  加密笔记自动读取密码（可选）
                </div>
                <p className="text-[12px] text-muted">
                  配置后，后台增量消化可自动解密使用该密码的加密笔记（密码由面板主密钥加密存储，且仅在开启「同步凭据」时跨端同步）。
                </p>
                <div className="flex flex-wrap items-center gap-2">
                  <input
                    type="password"
                    className="ui-input min-w-[200px] flex-1"
                    placeholder={cfg.has_note_unlock_password && !clearPw ? '已保存解锁密码（留空保持不变）' : '输入常用加密笔记密码'}
                    value={notePw}
                    onChange={(e) => {
                      setNotePw(e.target.value)
                      if (e.target.value) setClearPw(false)
                    }}
                  />
                  {cfg.has_note_unlock_password && !clearPw && (
                    <button type="button" className="ui-btn ui-btn-ghost text-[12px] text-tone-error" onClick={() => setClearPw(true)}>
                      清除已存密码
                    </button>
                  )}
                  {clearPw && <span className="text-[12px] text-tone-warn">保存后将清除密码</span>}
                </div>

                <div className="grid grid-cols-1 gap-3 border-t border-hairline-soft pt-3 sm:grid-cols-3">
                  <Field label="日常增量回看天数">
                    <input
                      type="number"
                      min={1}
                      max={365}
                      className="ui-input font-mono"
                      value={cfg.note_digest_recent_days}
                      onChange={(e) => setCfg({ ...cfg, note_digest_recent_days: Number(e.target.value) })}
                    />
                  </Field>
                  <Field label="单批最多消化篇数">
                    <input
                      type="number"
                      min={1}
                      max={20}
                      className="ui-input font-mono"
                      value={cfg.note_digest_batch_size}
                      onChange={(e) => setCfg({ ...cfg, note_digest_batch_size: Number(e.target.value) })}
                    />
                  </Field>
                  <Field label="单批明文字符上限">
                    <input
                      type="number"
                      min={2000}
                      max={100000}
                      step={2000}
                      className="ui-input font-mono"
                      value={cfg.note_digest_max_chars}
                      onChange={(e) => setCfg({ ...cfg, note_digest_max_chars: Number(e.target.value) })}
                    />
                  </Field>
                </div>

                <div className="flex flex-wrap items-center gap-2 border-t border-hairline-soft pt-3">
                  <button type="button" className="ui-btn ui-btn-primary h-8 text-[12px]" disabled={!!digesting} onClick={() => void runDigest('recent')}>
                    {digesting === 'recent' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
                    增量消化近期笔记
                  </button>
                  <button type="button" className="ui-btn h-8 text-[12px]" disabled={!!digesting} onClick={() => void runDigest('backfill')}>
                    {digesting === 'backfill' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
                    分批回溯更早历史笔记
                  </button>
                  {memory?.locked_skipped_last ? (
                    <span className="text-[11.5px] text-tone-warn">上次有 {memory.locked_skipped_last} 篇加密笔记密码未匹配已跳过</span>
                  ) : null}
                </div>
              </div>

              {memory && memory.recent_digests.length > 0 && (
                <div className="space-y-1.5">
                  <div className="text-[12px] font-medium text-muted">最近已消化笔记摘要（跨端同步，未改动不重读）</div>
                  <div className="max-h-48 space-y-1.5 overflow-y-auto pr-1">
                    {memory.recent_digests.map((d) => (
                      <div key={d.note_id} className="rounded-lg border border-hairline-soft bg-surface px-3 py-2 text-[12px]">
                        <div className="flex items-center justify-between gap-2">
                          <span className="truncate font-medium text-ink">
                            {d.title || '无标题'} {d.source_locked ? '🔒' : ''}
                          </span>
                          <span className="shrink-0 font-mono text-[10.5px] text-muted-soft">{d.digested_at.slice(0, 10)}</span>
                        </div>
                        {d.summary && <p className="mt-0.5 text-body">{d.summary}</p>}
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </div>
          )}

          {tab === 'profile' && (
            <div className="space-y-3">
              {memory?.profile.needs_rebuild && (
                <Notice tone="warn">你近期排除了部分已消化笔记，建议点击「根据当前摘要重整画像」以彻底清除残留痕迹。</Notice>
              )}
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-1.5 text-[12.5px] text-muted">
                  <Brain className="h-4 w-4 text-primary" />
                  <span>这是 AI 每次规划读取的紧凑日常画像（可自由修改；写入 `## 固定偏好` 段落不会被增量覆盖）。</span>
                </div>
                <button type="button" className="ui-btn h-7 shrink-0 px-2.5 text-[11.5px]" disabled={rebuilding} onClick={() => void rebuildProfile()}>
                  {rebuilding ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
                  重整画像
                </button>
              </div>
              <textarea
                rows={11}
                className="ui-input w-full font-mono text-[12.5px] leading-relaxed"
                placeholder="尚未生成个人画像。先点击「笔记记忆与加密 → 增量消化近期笔记」，或直接在此写下你的背景、日常节奏与固定偏好…"
                value={profileDraft}
                onChange={(e) => setProfileDraft(e.target.value)}
              />
              <div className="flex justify-end">
                <button type="button" className="ui-btn ui-btn-primary h-8 text-[12px]" disabled={savingProfile} onClick={() => void saveProfile()}>
                  {savingProfile ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
                  保存个人画像
                </button>
              </div>
            </div>
          )}

          {tab !== 'profile' && (
            <div className="flex items-center justify-between border-t border-hairline-soft pt-3">
              <span className="inline-flex items-center gap-1 text-[11.5px] text-muted">
                <Sliders className="h-3.5 w-3.5" /> 数据源与作息设置会随「全局偏好」同步到其他设备
              </span>
              <div className="flex gap-2">
                <button type="button" className="ui-btn ui-btn-primary" disabled={saving} onClick={() => void saveSettings()}>
                  {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
                  保存设置
                </button>
              </div>
            </div>
          )}
        </div>
      )}
    </div>
  )
}
