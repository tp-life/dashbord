/** 首页周报仅展示宿主按已授权来源汇总的结果，已保存的正文不在前端持久化。 */
import { useMarketConnector } from '../shell/useMarketConnector'
import { useCallback, useEffect, useRef, useState } from 'react'
import {
  AlertTriangle,
  ArrowDownRight,
  ArrowUpRight,
  BookOpen,
  CalendarRange,
  Check,
  FileText,
  Loader2,
  RefreshCw,
  Settings2,
  Sparkles,
} from 'lucide-react'
import { api } from '../api'
import { MorningBriefingBar } from '../components/MorningBriefingBar'
import { Dialog, SettingRow, Switch, Notice, Tag, Widget } from '@workbench/ui'
import { openLink, useLiveEvent, useFeatures, useShellChrome } from '@workbench/shell'

interface WeeklyMetric {
  label: string
  current: number
  previous: number
  no_previous?: boolean
  unit?: string
}

interface WeeklyListItem {
  title: string
  detail?: string
}

interface WeeklySection {
  module: string
  title: string
  metrics?: WeeklyMetric[]
  lists?: Record<string, WeeklyListItem[]>
  local_only?: boolean
  error?: string
}

interface CachedWeeklyReport {
  week: string
  note_id?: string
  overview: string
  next_steps?: string[]
  markdown: string
  generated_at: number
}

interface WeeklyReviewSettings {
  auto_enabled: boolean
  weekday: number // 0 代表周日，6 代表周六
  hour: number
  minute: number
  modules: string[]
  parent_note_id?: string
}

interface WeeklyReviewLocal {
  auto_gen_on_this_device: boolean
  last_auto_week?: string
}

interface WeeklyCurrentResponse {
  week: string
  from: string
  to: string
  sections: WeeklySection[]
  last_report?: CachedWeeklyReport | null
  settings: WeeklyReviewSettings
  local: WeeklyReviewLocal
}

const WEEKDAYS = ['周日', '周一', '周二', '周三', '周四', '周五', '周六']

const ALL_WEEKLY_MODULES = [
  { id: 'practice', label: '学习' },
  { id: 'codelab', label: '源码' },
  { id: 'rss', label: '阅读' },
  { id: 'books', label: '书架' },
  { id: 'projects', label: '项目' },
  { id: 'collect', label: '收藏' },
  { id: 'assets', label: '素材' },
  { id: 'market', label: '行情' },
  { id: 'github', label: 'GitHub' },
  { id: 'deploy', label: '部署' },
  { id: 'hot', label: '热点' },
  { id: 'schedule', label: '日程待办' },
  { id: 'notes', label: '笔记' },
  { id: 'warnings', label: '自我警示' },
  { id: 'activity', label: '活动流（本机）' },
]

/** 接收 active（boolean，首页是否激活），返回回顾组件。读取和生成失败在组件内提示。 */
export function WeeklyReviewWidget({ active }: { active: boolean }) {
  const { notify, confirm } = useShellChrome()
  const { enabled: featureEnabled } = useFeatures()
  const market = useMarketConnector()
  const notesEnabled = featureEnabled('notes')

  const [data, setData] = useState<WeeklyCurrentResponse | null>(null)
  const [loading, setLoading] = useState(false)
  const [generating, setGenerating] = useState(false)
  const [error, setError] = useState('')
  const [previewMD, setPreviewMD] = useState<string | null>(null)
  const [settingsOpen, setSettingsOpen] = useState(false)

  // 编辑草稿与已保存范围分离，取消时不影响其他设备。
  const [editSettings, setEditSettings] = useState<WeeklyReviewSettings | null>(null)
  const [editLocalAuto, setEditLocalAuto] = useState(false)
  const [savingSettings, setSavingSettings] = useState(false)

  const revision = useRef(0)
  const abortRef = useRef<AbortController | null>(null)
  /** 无参数，返回 Promise<void>。刷新失败只提示当前请求的错误，旧请求不能恢复过期的笔记内容。 */
  const load = useCallback(async () => {
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    const current = ++revision.current
    setLoading(true)
    setError('')
    try {
      const res = await api<WeeklyCurrentResponse>('/api/workspace/weekly/current', { signal: ctl.signal })
      if (!ctl.signal.aborted && current === revision.current) setData(res)
    } catch (e: any) {
      if (!ctl.signal.aborted && current === revision.current) setError(e?.message || '加载每周回顾失败')
    } finally {
      if (!ctl.signal.aborted && current === revision.current) setLoading(false)
    }
  }, [])

  /** 切离首页或开关变更即作废并中止在途请求，释放 HTTP/1.1 连接并清掉旧笔记视图。 */
  useEffect(() => {
    setData(null)
    if (active) void load()
    return () => {
      revision.current += 1
      abortRef.current?.abort()
    }
  }, [active, notesEnabled, load])

  /** 接收宿主事件，失权后立即隐藏关联内容。只在当前页面可见时刷新，错误由 load 提示。 */
  useLiveEvent((ev) => {
    if (!active) return
    if (['preferences.changed', 'notes.changed', 'weekly.generated', 'reset'].includes(ev.type)) {
      setData((prev) => prev?.last_report?.note_id ? { ...prev, last_report: null } : prev)
      void load()
    }
  })

  /** 接收 force（boolean，是否确认重写），返回 Promise<void>。写入错误只提示核实，不自动重试。 */
  const generate = async (force: boolean) => {
    setGenerating(true)
    setError('')
    try {
      const rep = await api<CachedWeeklyReport>('/api/workspace/weekly/generate', {
        method: 'POST',
        body: JSON.stringify({ force }),
      })
      // 发布期间权限可以改变，首页通过读取接口获取最新可见版本，避免直接使用旧写入回执。
      void load()
      notify('已生成本周周报')
      if (!rep.note_id && rep.markdown) {
        setPreviewMD(rep.markdown)
      }
    } catch (e: any) {
      setError(e?.message || '生成周报失败')
    } finally {
      setGenerating(false)
    }
  }

  const requestGenerate = () => {
    if (isCurrentWeekGenerated) {
      confirm({
        title: '重新生成本周周报？',
        description: '系统将重新汇总本周数据与 AI 复盘，更新同一篇周报笔记（并在历史版本留档）；你在「## 我的反思」中写下的内容将被完整保留。',
        confirmLabel: '确认重新生成',
        danger: false,
        onConfirm: () => generate(true),
      })
      return
    }
    void generate(false)
  }

  const openSettings = () => {
    if (!data) return
    setEditSettings({ ...data.settings, modules: [...(data.settings.modules || [])] })
    setEditLocalAuto(!!data.local?.auto_gen_on_this_device)
    setSettingsOpen(true)
  }

  const saveSettings = async () => {
    if (!editSettings) return
    setSavingSettings(true)
    try {
      const res = await api<WeeklyCurrentResponse>('/api/workspace/weekly/settings', {
        method: 'PUT',
        body: JSON.stringify({
          settings: editSettings,
          local: { auto_gen_on_this_device: editLocalAuto },
        }),
      })
      setData((prev) => (prev ? { ...prev, settings: res.settings, local: res.local } : prev))
      setSettingsOpen(false)
      notify('已保存每周回顾设置')
      void load()
    } catch (e: any) {
      notify(e?.message || '保存设置失败', true)
    } finally {
      setSavingSettings(false)
    }
  }

  /**
   * 接收 id（string，来源标识），更新选择草稿，无返回值。取消最后一项时提示并保留原选择。
   * 空数组在同步协议中代表全部。保留较新设备登记的未知来源，避免仅凭数量把部分选择扩展成全部。
   */
  const toggleMod = (id: string) => {
    if (!editSettings) return
    const cur = editSettings.modules || []
    const effective = cur.length === 0 ? ALL_WEEKLY_MODULES.map((m) => m.id) : cur
    const next = effective.includes(id) ? effective.filter((x) => x !== id) : [...effective, id]
    const selected = new Set(next)
    if (!ALL_WEEKLY_MODULES.some((item) => (item.id !== 'market' || market) && selected.has(item.id))) {
      notify('请至少保留一个汇总来源', true)
      return
    }
    const all = selected.size === ALL_WEEKLY_MODULES.length && ALL_WEEKLY_MODULES.every((item) => selected.has(item.id))
    setEditSettings({ ...editSettings, modules: all ? [] : [...selected] })
  }

  // 失败来源不计为零。只显示来源名称，避免把底层存储错误交给页面。
  const missing = (data?.sections || []).filter((section) => section.error)
    .map((section) => ALL_WEEKLY_MODULES.find((item) => item.id === section.module)?.label || section.title)
  const allMetrics: { mod: string; label: string; current: number; previous: number; noPrevious?: boolean; unit: string; localOnly?: boolean }[] = []
  for (const sec of data?.sections || []) {
    for (const m of sec.metrics || []) {
      allMetrics.push({
        mod: sec.title,
        label: m.label,
        current: m.current,
        previous: m.previous,
        noPrevious: m.no_previous,
        unit: m.unit || '',
        localOnly: sec.local_only,
      })
    }
  }
  const activeMetrics = allMetrics.filter((m) => m.current > 0 || m.previous > 0)
  const displayMetrics = (activeMetrics.length > 0 ? activeMetrics : allMetrics).slice(0, 6)

  const report = data?.last_report?.note_id && !notesEnabled ? null : data?.last_report || null
  const isCurrentWeekGenerated = Boolean(report && data && report.week === data.week)

  return (
    <>
      <Widget
        title="每周回顾"
        icon={CalendarRange}
        iconTone="text-primary bg-primary-soft border-primary/20"
        meta={data?.week && <Tag mono>{data.week}</Tag>}
        actions={
          <>
            <button
              type="button"
              onClick={requestGenerate}
              disabled={generating}
              className="ui-btn ui-btn-sm"
              title={isCurrentWeekGenerated ? '重新生成本周周报（保留「我的反思」）' : '生成本周周报'}
            >
              {generating ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5 text-primary" />}
              {isCurrentWeekGenerated ? '重新生成' : '立即生成'}
            </button>
            <button type="button" onClick={openSettings} aria-label="每周回顾设置" title="每周回顾设置" className="ui-icon-btn h-7 w-7">
              <Settings2 className="h-3.5 w-3.5" />
            </button>
          </>
        }
      >
        <div className="flex-1 space-y-3.5 overflow-y-auto p-4">
          <MorningBriefingBar />
          {error && (
            <Notice tone="error" icon={AlertTriangle}>
              {error}
            </Notice>
          )}

          {loading && !data ? (
            <div className="space-y-3">
              <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3">
                {Array.from({ length: 6 }, (_, i) => (
                  <div key={i} className="ui-skeleton h-14 rounded-lg" />
                ))}
              </div>
              <div className="ui-skeleton h-20 rounded-lg" />
            </div>
          ) : (
            <>
              {missing.length > 0 && (
                <Notice tone="error" icon={AlertTriangle}>
                  {missing.join('、')}的统计暂不可用，本次汇总将跳过这些来源。
                </Notice>
              )}
              <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3">
                {displayMetrics.map((m, idx) => {
                  const diff = m.noPrevious ? 0 : m.current - m.previous
                  return (
                    <div key={`${m.mod}-${m.label}-${idx}`} className="rounded-lg border border-hairline-soft bg-surface px-3 py-2">
                      <div className="flex items-center justify-between gap-1 text-[11px] text-muted">
                        <span className="truncate">{m.label}</span>
                        {m.localOnly && <span className="shrink-0 text-[10px] text-muted-soft">本机</span>}
                      </div>
                      <div className="mt-1 flex items-baseline justify-between gap-1">
                        <span className="font-mono text-[16px] font-semibold tabular-nums text-ink">
                          {m.current}
                          {m.unit && <span className="ml-0.5 text-[11px] font-normal text-muted">{m.unit}</span>}
                        </span>
                        {diff !== 0 && (
                          <span className={`inline-flex items-center font-mono text-[11px] tabular-nums ${diff > 0 ? 'text-tone-ok' : 'text-tone-warn'}`}>
                            {diff > 0 ? <ArrowUpRight className="h-3 w-3" /> : <ArrowDownRight className="h-3 w-3" />}
                            {diff > 0 ? `+${diff}` : diff}
                          </span>
                        )}
                      </div>
                    </div>
                  )
                })}
              </div>

              {/* 仅展示最近一次已重新核对的结果。 */}
              {report ? (
                <div className="space-y-2.5 rounded-xl border border-hairline-soft bg-surface p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="text-[12px] font-medium text-ink">
                      最近周报 · <span className="font-mono text-muted">{report.week}</span>
                    </span>
                    {report.note_id && notesEnabled ? (
                      <button
                        type="button"
                        onClick={() => openLink({ module: 'notes', ref: report.note_id })}
                        className="ui-btn ui-btn-sm ui-btn-ghost text-primary"
                      >
                        <BookOpen className="h-3.5 w-3.5" />
                        打开周报笔记
                      </button>
                    ) : (
                      <button type="button" onClick={() => setPreviewMD(report.markdown)} className="ui-btn ui-btn-sm ui-btn-ghost text-primary">
                        <FileText className="h-3.5 w-3.5" />
                        查看周报
                      </button>
                    )}
                  </div>
                  {report.overview && <p className="line-clamp-3 text-[13px] leading-relaxed text-body">{report.overview}</p>}
                  {report.next_steps && report.next_steps.length > 0 && (
                    <ul className="space-y-1.5 border-t border-hairline-soft pt-2">
                      {report.next_steps.slice(0, 3).map((step, i) => (
                        <li key={i} className="flex items-start gap-2 text-[12px] text-body">
                          <span className="mt-0.5 inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full bg-primary-soft font-mono text-[10px] font-medium text-primary-ink">
                            {i + 1}
                          </span>
                          <span>{step}</span>
                        </li>
                      ))}
                    </ul>
                  )}
                </div>
              ) : (
                <div className="flex items-center justify-between gap-2 rounded-lg border border-dashed border-hairline px-3.5 py-2.5 text-[12px] text-muted">
                  <span>
                    {data?.from} – {data?.to} 尚未生成周报
                    {data?.settings?.auto_enabled && data?.local?.auto_gen_on_this_device
                      ? `（将于${WEEKDAYS[data.settings.weekday]} ${String(data.settings.hour).padStart(2, '0')}:${String(data.settings.minute).padStart(2, '0')} 自动生成）`
                      : ''}
                  </span>
                  <button type="button" onClick={() => void load()} aria-label="刷新统计" title="刷新统计" className="ui-icon-btn h-7 w-7 shrink-0">
                    <RefreshCw className="h-3.5 w-3.5" />
                  </button>
                </div>
              )}
            </>
          )}
        </div>
      </Widget>

      {/* Markdown preview modal */}
      <Dialog
        open={previewMD !== null}
        wide
        title="每周回顾 Markdown"
        onClose={() => setPreviewMD(null)}
        footer={
          <button type="button" onClick={() => setPreviewMD(null)} className="ui-btn">
            关闭
          </button>
        }
      >
        <pre className="max-h-[60vh] overflow-auto whitespace-pre-wrap rounded-lg border border-hairline-soft bg-surface p-4 font-mono text-[12px] leading-relaxed text-body">
          {previewMD}
        </pre>
      </Dialog>

      {/* Settings modal */}
      <Dialog
        open={settingsOpen && Boolean(editSettings)}
        title="每周回顾设置"
        description="配置周报定时生成策略与纳入汇总的数据模块。"
        onClose={() => setSettingsOpen(false)}
        footer={
          <>
            <button type="button" onClick={() => setSettingsOpen(false)} className="ui-btn">
              取消
            </button>
            <button type="button" disabled={savingSettings} onClick={saveSettings} className="ui-btn ui-btn-primary">
              {savingSettings && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              保存
            </button>
          </>
        }
      >
        {editSettings && (
          <div className="space-y-4">
            <div className="divide-y divide-hairline-soft rounded-xl border border-hairline-soft bg-surface px-4">
              <SettingRow title="启用定时自动生成" description="跨设备同步此定时策略">
                <Switch
                  label="启用定时自动生成"
                  checked={editSettings.auto_enabled}
                  onChange={(v) => setEditSettings({ ...editSettings, auto_enabled: v })}
                />
              </SettingRow>
              <SettingRow title="由本机负责自动生成" description="仅本机生效（不同步），避免多台设备重复触发">
                <Switch label="由本机负责自动生成" checked={editLocalAuto} onChange={setEditLocalAuto} />
              </SettingRow>
            </div>

            <div>
              <span className="ui-label">定时生成时间</span>
              <div className="flex flex-wrap items-center gap-2">
                <select
                  value={editSettings.weekday}
                  onChange={(e) => setEditSettings({ ...editSettings, weekday: Number(e.target.value) })}
                  className="ui-select w-28"
                >
                  {WEEKDAYS.map((w, i) => (
                    <option key={i} value={i}>
                      每{w}
                    </option>
                  ))}
                </select>
                <input
                  type="number"
                  min={0}
                  max={23}
                  value={editSettings.hour}
                  onChange={(e) => setEditSettings({ ...editSettings, hour: Math.max(0, Math.min(23, Number(e.target.value) || 0)) })}
                  className="ui-input w-16 text-center font-mono"
                />
                <span className="text-muted">:</span>
                <input
                  type="number"
                  min={0}
                  max={59}
                  value={editSettings.minute}
                  onChange={(e) => setEditSettings({ ...editSettings, minute: Math.max(0, Math.min(59, Number(e.target.value) || 0)) })}
                  className="ui-input w-16 text-center font-mono"
                />
              </div>
            </div>

            <div>
              <span className="ui-label">纳入汇总的模块（未启用的功能模块自动跳过）</span>
              <div className="flex flex-wrap gap-1.5">
                {ALL_WEEKLY_MODULES.map((m) => {
                  // 隐藏不可用的外部来源，不改变已同步的选择，重装后仍可继续使用。
                  if (m.id === 'market' && !market) return null
                  const activeMod = editSettings.modules.length === 0 || editSettings.modules.includes(m.id)
                  return (
                    <button
                      key={m.id}
                      type="button"
                      aria-pressed={activeMod}
                      onClick={() => toggleMod(m.id)}
                      className={`inline-flex items-center gap-1 rounded-md border px-2.5 py-1 text-[12px] transition-colors ${
                        activeMod
                          ? 'border-primary/40 bg-primary-soft font-medium text-primary-ink'
                          : 'border-hairline bg-surface text-muted hover:text-ink'
                      }`}
                    >
                      {activeMod && <Check className="h-3 w-3" />}
                      {m.label}
                    </button>
                  )
                })}
              </div>
            </div>
          </div>
        )}
      </Dialog>
    </>
  )
}
