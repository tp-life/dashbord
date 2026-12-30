// 学习统计聚合题型覆盖与卡片回忆，独立知识点的五级评价由掌握度页按场景展示。
import { useEffect, useState } from 'react'
import { BarChart3, BookOpen, Flame, Layers } from 'lucide-react'
import { Card, MeterBar, Page, PageHeader, Pill, StatGrid, StatTile } from './runtime'
import { ActivityHeatmap } from './ActivityHeatmap'
import { practiceApi, type PracticeStats } from './api'

/** StatsView 接收刷新序号 rev（数字），返回学习统计。读取失败保留已有结果。 */
export function StatsView({ rev }: { rev: number }) {
  const [st, setSt] = useState<PracticeStats | null>(null)
  useEffect(() => {
    practiceApi.stats().then(setSt).catch(() => {})
  }, [rev])

  return (
    <Page>
      <PageHeader title="学习统计" description="题型覆盖与验证、牌组遗忘率与最容易遗忘的知识卡片排行。" />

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
          <StatGrid cols={st.hide_streak ? 3 : 4}>
            <StatTile
              label="已解决题目"
              value={st.solved_problems}
              icon={BookOpen}
              hint={`简 ${st.difficulty.Easy || 0} · 中 ${st.difficulty.Medium || 0} · 难 ${st.difficulty.Hard || 0}`}
            />
            <StatTile label="做题 / 复习记录" value={`${st.total_attempts} / ${st.total_card_revs}`} icon={BarChart3} />
            <StatTile label="知识卡片总数" value={st.total_cards} icon={Layers} />
            {!st.hide_streak && <StatTile label="连续打卡" value={st.streak} unit="天" tone={st.streak > 0 ? 'ok' : 'neutral'} icon={Flame} />}
          </StatGrid>

          <Card title="最近 90 天" description="做题、复习卡片和完成源码阅读步骤都算一次">
            <ActivityHeatmap data={st.heatmap || {}} />
          </Card>

          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <Card title="题型覆盖与验证" description="题目覆盖率乘以近期独立验证比例。按全部历史作答加权，未验证只计入分母，每隔 30 天权重约降至 37%。">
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
                        <MeterBar value={pct} progress />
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
                        <span className="min-w-0 flex-1 truncate text-ink">{hc.front.replace(/[`*#]+/g, '').trim()}</span>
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
