import { useEffect, useState } from 'react'
import { emitSettingsChanged, moduleSettingsTab, useShell } from './runtime'
import { AIStatusCard } from './runtime'
import { PaneSaveBar } from './runtime'
import { Field, SettingRow, Switch } from './runtime'
import { Card } from './runtime'
import { practiceApi, type PracticeList, type PracticeSettings } from './api'

/** PracticeSettingsPane 无参数，返回学习偏好和本机授权表单。读取失败时禁止以默认值覆盖原设置。 */
export function PracticeSettingsPane() {
  const { notify } = useShell()
  const [loadError, setLoadError] = useState('')
  const [cfg, setCfg] = useState<PracticeSettings | null>(null)
  const [goPath, setGoPath] = useState('')
  const [privacy, setPrivacy] = useState({ interview_sync: false, interview_backup: false })
  const [pending, setPending] = useState(0)
  const [resolvedGo, setResolvedGo] = useState('')
  const [goErr, setGoErr] = useState('')
  const [saving, setSaving] = useState(false)
  const [lists, setLists] = useState<PracticeList[]>([])

  useEffect(() => {
    practiceApi
      .listLists()
      .then((r) => setLists(r.items || []))
      .catch(() => {})
    practiceApi
      .getSettings()
      .then((r) => {
        setCfg(r.settings)
        setPending(r.pending_sync)
        setPrivacy({ interview_sync: !!r.local?.interview_sync, interview_backup: !!r.local?.interview_backup })
        setGoPath(r.local?.go_binary_path || '')
        setResolvedGo(r.resolved_go || '')
        setGoErr(r.go_status_err || '')
      })
      .catch((e: unknown) => setLoadError(e instanceof Error ? e.message : '无法读取学习设置'))
  }, [])

  /** save 无参数，异步保存偏好和本机授权。失败时保留表单并显示错误。 */
  const save = async () => {
    if (!cfg) return
    setSaving(true)
    try {
      const result = await practiceApi.saveSettings({ settings: cfg, local: { go_binary_path: goPath, ...privacy } })
      setPending(result.pending_sync)
      notify(result.pending_sync ? '已保存到本机，等待同步登记' : '已保存学习设置')
      emitSettingsChanged(moduleSettingsTab('practice'))
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '保存失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="space-y-4">
      {loadError ? <p role="alert" className="text-tone-error">{loadError}</p> : !cfg ? (
        <div className="space-y-4">
          <div className="ui-skeleton h-56 rounded-xl" />
          <div className="ui-skeleton h-32 rounded-xl" />
        </div>
      ) : (
        <div className="space-y-4">
          <AIStatusCard />
          <Card title="学习偏好" description="以下偏好随学习模块自动多端同步">
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <Field label="每日推荐题数">
                <input
                  type="number"
                  min={1}
                  max={5}
                  value={cfg.daily_count}
                  onChange={(e) => setCfg({ ...cfg, daily_count: Number(e.target.value) })}
                  className="ui-input"
                />
              </Field>
              <Field label="推荐来源" hint="每天仅练一题且开启到期复习时优先复习。没有到期题时推荐每日题或题单中的下一题。">
                <select value={cfg.recommend_source || ''} onChange={(e) => setCfg({ ...cfg, recommend_source: e.target.value })} className="ui-select">
                  <option value="">薄弱题型</option>
                  {cfg.recommend_source && !lists.some((l) => l.id === cfg.recommend_source) && <option value={cfg.recommend_source}>本机没有的题单（按薄弱题型处理）</option>}
                  {lists.map((l) => (
                    <option key={l.id} value={l.id}>
                      按题单顺序：{l.name}
                    </option>
                  ))}
                </select>
              </Field>
              <Field label="难度偏好" hint={cfg.recommend_source ? '按题单推进时不看难度；题单做完后才生效。' : undefined}>
                <select value={cfg.difficulty_pref} onChange={(e) => setCfg({ ...cfg, difficulty_pref: e.target.value })} className="ui-select">
                  <option value="balanced">均衡</option>
                  <option value="easy">偏简单</option>
                  <option value="medium">偏中等</option>
                  <option value="hard">偏困难</option>
                </select>
              </Field>
              <Field label="每日新卡上限">
                <input
                  type="number"
                  min={1}
                  max={100}
                  value={cfg.daily_new_cards}
                  onChange={(e) => setCfg({ ...cfg, daily_new_cards: Number(e.target.value) })}
                  className="ui-input"
                />
              </Field>
              <Field label="每日复习卡上限">
                <input
                  type="number"
                  min={5}
                  max={500}
                  value={cfg.daily_max_reviews}
                  onChange={(e) => setCfg({ ...cfg, daily_max_reviews: Number(e.target.value) })}
                  className="ui-input"
                />
              </Field>
            </div>
            <div className="mt-4 divide-y divide-hairline-soft border-t border-hairline-soft">
              <SettingRow title="今日推荐包含到期复习题" description="优先将到期未复习的题目排进每日计划">
                <Switch
                  label="今日推荐包含到期复习题"
                  checked={cfg.include_review}
                  onChange={(v) => setCfg({ ...cfg, include_review: v })}
                />
              </SettingRow>
              <SettingRow title="在日程中显示「今日学习」全天条目" description="便于在日历与今日议程中一并追踪">
                <Switch
                  label="在日程中显示今日学习"
                  checked={cfg.show_in_calendar}
                  onChange={(v) => setCfg({ ...cfg, show_in_calendar: v })}
                />
              </SettingRow>
            </div>
          </Card>

          <Card title="隐私与数据授权" description="关闭学习同步后，普通学习记录仍会进入整机备份。面试授权只在本机生效，关闭后不会移除历史副本。">
            {pending > 0 && <p className="text-sm text-tone-warn">有 {pending} 项修改已保存在本机，正在等待同步登记。</p>}
            <SettingRow title="允许同步模拟面试" description="还需开启学习同步。包含面试对话、报告、衍生卡片和复习记录。">
              <Switch label="允许同步模拟面试" checked={privacy.interview_sync} onChange={v => setPrivacy({ ...privacy, interview_sync: v })} />
            </SettingRow>
            <SettingRow title="备份包含模拟面试" description="允许将面试对话、报告、衍生卡片和复习记录写入后续模块恢复时间点和整机备份。">
              <Switch label="备份包含模拟面试" checked={privacy.interview_backup} onChange={v => setPrivacy({ ...privacy, interview_backup: v })} />
            </SettingRow>
          </Card>

          <Card title="本机 Go 工具链" description="仅在本机生效，不参与多端同步">
            <Field
              label="go 可执行文件路径"
              hint={resolvedGo ? `当前生效：${resolvedGo}` : goErr || '未检测到 Go，留空将自动从 PATH 查找'}
            >
              <input
                value={goPath}
                onChange={(e) => setGoPath(e.target.value)}
                placeholder="留空自动从 PATH 查找，或填绝对路径如 /usr/local/go/bin/go"
                className="ui-input font-mono"
              />
            </Field>
          </Card>
        </div>
      )}
      <PaneSaveBar saving={saving} onSave={save} />
    </div>
  )
}
