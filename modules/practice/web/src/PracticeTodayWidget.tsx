// 今日学习与每日一题共用授权范围内的同批推荐。休假期间只显示管理入口，不把暂停当作完成。
import { Flame } from 'lucide-react'
import { Pill, Tag, Widget } from './runtime'
import { DIFF_META } from './shared'
import { useHomeSummary } from './useHomeSummary'

/** PracticeTodayWidget 接收可选启用标志，返回今日安排和分类复习入口。失败时清空上一轮数据，允许手动重试。 */
export function PracticeTodayWidget({ active = true }: { active?: boolean }) {
  const { data: plan, failed, reload } = useHomeSummary('today', active)
  if (!active) return null
  return (
    <Widget
      title="今日学习"
      icon={Flame}
      iconTone="text-primary bg-primary-soft border-primary/20"
      href="#practice/today"
      linkLabel="进入学习"
      meta={
        plan && !plan.review_paused && (
          <span className="font-mono text-[11px] font-normal tabular-nums text-muted">
            {plan.daily_done}/{(plan.items?.length ?? 0)}{!plan.hide_streak && <> · 连续 {plan.streak} 天</>}
          </span>
        )
      }
    >
      {failed ? <button className="p-4 text-sm text-muted" onClick={reload}>读取失败，重新读取</button> : plan?.review_paused ? <a href="#practice/review" className="p-4 text-sm text-muted">复习派题已暂停 · 管理休假</a> : <div className="flex flex-1 flex-col gap-3 p-4">
        <div className="grid grid-cols-2 gap-2.5">
          <a
            href="#practice/review:problems"
            className="rounded-lg border border-hairline-soft bg-surface px-3 py-2 transition-colors hover:border-hairline-strong"
          >
            <div className="text-[11px] text-muted">待复习题目</div>
            <div className={`mt-0.5 font-mono text-[16px] font-semibold tabular-nums ${(plan?.due_problems ?? 0) > 0 ? 'text-tone-warn' : 'text-ink'}`}>
              {plan?.due_problems ?? 0}
            </div>
          </a>
          <a
            href="#practice/review:cards"
            className="rounded-lg border border-hairline-soft bg-surface px-3 py-2 transition-colors hover:border-hairline-strong"
          >
            <div className="text-[11px] text-muted">待复习卡片</div>
            <div className={`mt-0.5 font-mono text-[16px] font-semibold tabular-nums ${(plan?.due_cards ?? 0) > 0 ? 'text-primary' : 'text-ink'}`}>
              {plan?.due_cards ?? 0}
            </div>
          </a>
        </div>

        {!plan ? (
          <div className="space-y-1.5">
            <div className="ui-skeleton h-7" />
            <div className="ui-skeleton h-7" />
          </div>
        ) : (plan.items?.length ?? 0) === 0 ? (
          <div className="py-4 text-center text-[12px] text-muted">{plan.accepted ? '已采纳的计划中没有题目' : '今日暂无推荐题目'}</div>
        ) : (
          <div className="divide-y divide-hairline-soft">
            {plan.items.map((it) => {
              const dm = DIFF_META[it.difficulty]
              return (
                <a
                  key={it.slug}
                  href={`#practice/daily:${it.slug}`}
                  className="ui-row-hover flex items-center justify-between gap-2 rounded-md px-1.5 py-2 text-[13px]"
                >
                  <span className="truncate text-ink">{it.title_cn || it.title}</span>
                  {it.done_today ? (
                    <Pill tone="ok">已完成</Pill>
                  ) : dm ? (
                    <Tag>{dm.label}</Tag>
                  ) : it.difficulty ? (
                    <Tag>{it.difficulty}</Tag>
                  ) : null}
                </a>
              )
            })}
          </div>
        )}
      </div>}
    </Widget>
  )
}
