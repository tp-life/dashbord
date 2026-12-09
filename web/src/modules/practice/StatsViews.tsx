import { useEffect, useState } from 'react'
import { BarChart3, BookOpen, Flame, Layers, Loader2 } from 'lucide-react'
import { useShell } from '../../shell/context'
import { AIStatusCard } from '../../components/settings/AIStatusCard'
import { Field, SettingRow, Switch } from '../../ui/forms'
import { Card, MeterBar, Page, PageHeader, Pill, StatGrid, StatTile } from '../../ui/kit'
import { practiceApi, type PracticeSettings, type PracticeStats } from './api'

export function StatsView({ rev }: { rev: number }) {
  const [st, setSt] = useState<PracticeStats | null>(null)
  useEffect(() => {
    practiceApi.stats().then(setSt).catch(() => {})
  }, [rev])

  return (
    <Page>
      <PageHeader title="学习统计" description="题型掌握度、牌组遗忘率与最容易遗忘的知识卡片排行。" />

      {!st ? (
        <div className="space-y-4">
          <StatGrid cols={4}>
            {Array.from({ length: 4 }, (_, i) => (
              <div key={i} className="ui-skeleton h-28 rounded-xl" />
            ))}
          </StatGrid>
          <div className="ui-skeleton h-64 rounded-xl" />
        </div>
      ) : (
        <>
          <StatGrid cols={4}>
            <StatTile
              label="已解决题目"
              value={st.solved_problems}
              icon={BookOpen}
              hint={`简 ${st.difficulty.Easy || 0} · 中 ${st.difficulty.Medium || 0} · 难 ${st.difficulty.Hard || 0}`}
            />
            <StatTile label="做题 / 复习记录" value={`${st.total_attempts} / ${st.total_card_revs}`} icon={BarChart3} />
            <StatTile label="知识卡片总数" value={st.total_cards} icon={Layers} />
            <StatTile label="连续打卡" value={st.streak} unit="天" tone={st.streak > 0 ? 'ok' : 'neutral'} icon={Flame} />
          </StatGrid>

          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <Card title="题型掌握度" description="综合覆盖率与近期独立通过率计算">
              {(st.tag_mastery || []).length === 0 ? (
                <div className="py-6 text-center text-[13px] text-muted">暂无做题统计</div>
              ) : (
                <div className="space-y-3">
                  {(st.tag_mastery || []).slice(0, 12).map((tm) => {
                    const pct = Math.min(100, Math.round(tm.score * 100))
                    return (
                      <div key={tm.tag} className="space-y-1.5 text-[13px]">
                        <div className="flex items-center justify-between gap-2">
                          <span className="font-medium text-ink">{tm.tag}</span>
                          <span className="font-mono text-[12px] tabular-nums text-muted">
                            {tm.solved}/{tm.total} · {pct}%
                          </span>
                        </div>
                        <MeterBar value={pct} />
                      </div>
                    )
                  })}
                </div>
              )}
            </Card>

            <div className="space-y-4">
              <Card title="牌组遗忘率" flush>
                {(st.deck_stats || []).length === 0 ? (
                  <div className="p-6 text-center text-[13px] text-muted">暂无牌组统计</div>
                ) : (
                  <div className="divide-y divide-hairline-soft">
                    {st.deck_stats.map((ds) => (
                      <div key={ds.deck_id} className="flex flex-wrap items-center justify-between gap-2 px-4 py-3 text-[13px] sm:px-5">
                        <span className="font-medium text-ink">
                          {ds.name} <span className="font-mono text-[12px] text-muted">({ds.card_count} 卡)</span>
                        </span>
                        <span className="font-mono text-[12px] tabular-nums text-muted">
                          复习 {ds.reviews} · 遗忘率 {ds.lapse_rate}%
                        </span>
                      </div>
                    ))}
                  </div>
                )}
              </Card>

              <Card title="最常忘的 10 张卡片" flush>
                {(st.hardest_cards || []).length === 0 ? (
                  <div className="p-6 text-center text-[13px] text-muted">暂无遗忘记录</div>
                ) : (
                  <div className="divide-y divide-hairline-soft">
                    {st.hardest_cards.map((hc) => (
                      <div key={hc.card_id} className="flex items-center justify-between gap-3 px-4 py-3 text-[13px] sm:px-5">
                        <span className="min-w-0 flex-1 truncate text-ink">{hc.front}</span>
                        <Pill tone="error">
                          忘 {hc.lapses}/{hc.reviews}
                        </Pill>
                      </div>
                    ))}
                  </div>
                )}
              </Card>
            </div>
          </div>
        </>
      )}
    </Page>
  )
}

// ---------------------------------------------------------------- Settings

export function SettingsView({ rev, onReload }: { rev: number; onReload: () => void }) {
  const { notify } = useShell()
  const [cfg, setCfg] = useState<PracticeSettings | null>(null)
  const [goPath, setGoPath] = useState('')
  const [resolvedGo, setResolvedGo] = useState('')
  const [goErr, setGoErr] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    practiceApi
      .getSettings()
      .then((r) => {
        setCfg(r.settings)
        setGoPath(r.local?.go_binary_path || '')
        setResolvedGo(r.resolved_go || '')
        setGoErr(r.go_status_err || '')
      })
      .catch(() => {})
  }, [rev])

  const save = async () => {
    if (!cfg) return
    setSaving(true)
    try {
      await practiceApi.saveSettings({ settings: cfg, local: { go_binary_path: goPath } })
      notify('已保存学习设置')
      onReload()
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '保存失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Page>
      <PageHeader
        title="学习设置"
        description="配置每日题目与卡片配额，以及本机 Go 运行环境路径。"
        actions={
          <button type="button" disabled={!cfg || saving} onClick={save} className="ui-btn ui-btn-primary">
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存设置
          </button>
        }
      />

      {!cfg ? (
        <div className="max-w-2xl space-y-4">
          <div className="ui-skeleton h-56 rounded-xl" />
          <div className="ui-skeleton h-32 rounded-xl" />
        </div>
      ) : (
        <div className="max-w-2xl space-y-4">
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
              <Field label="难度偏好">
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
    </Page>
  )
}

// ---------------------------------------------------------------- Workbench Widget
