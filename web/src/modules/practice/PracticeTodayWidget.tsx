import { useCallback, useEffect, useState } from 'react'
import { Flame } from 'lucide-react'
import { useLiveEvent } from '../../shell/live'
import { Pill, Tag } from '../../ui/kit'
import { Widget } from '../../workbench/HomeWidgets'
import { practiceApi, type TodayPlan } from './api'
import { DIFF_META } from './shared'

export function PracticeTodayWidget({ active = true }: { active?: boolean }) {
  const [plan, setPlan] = useState<TodayPlan | null>(null)
  const load = useCallback(() => {
    if (!active) return
    practiceApi.today().then(setPlan).catch(() => {})
  }, [active])
  useEffect(load, [load])
  useLiveEvent((ev) => {
    if (ev.type === 'practice.changed' || ev.type === 'reset') load()
  })

  return (
    <Widget
      title="今日学习"
      icon={Flame}
      iconTone="text-primary bg-primary-soft border-primary/20"
      href="#practice/today"
      linkLabel="进入学习"
      meta={
        plan && (
          <span className="font-mono text-[11px] font-normal tabular-nums text-muted">
            {plan.daily_done}/{plan.items.length} · 连续 {plan.streak} 天
          </span>
        )
      }
    >
      <div className="flex flex-1 flex-col gap-3 p-4">
        <div className="grid grid-cols-2 gap-2.5">
          <a
            href="#practice/review"
            className="rounded-lg border border-hairline-soft bg-surface px-3 py-2 transition-colors hover:border-hairline-strong"
          >
            <div className="text-[11px] text-muted">待复习题目</div>
            <div className={`mt-0.5 font-mono text-[16px] font-semibold tabular-nums ${(plan?.due_problems ?? 0) > 0 ? 'text-tone-warn' : 'text-ink'}`}>
              {plan?.due_problems ?? 0}
            </div>
          </a>
          <a
            href="#practice/review"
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
        ) : plan.items.length === 0 ? (
          <div className="py-4 text-center text-[12px] text-muted">今日暂无推荐题目</div>
        ) : (
          <div className="divide-y divide-hairline-soft">
            {plan.items.map((it) => {
              const dm = DIFF_META[it.difficulty]
              return (
                <a
                  key={it.slug}
                  href={`#practice/problem:${it.slug}`}
                  className="ui-row-hover flex items-center justify-between gap-2 rounded-md px-1.5 py-2 text-[13px]"
                >
                  <span className="truncate text-ink">{it.title_cn || it.title}</span>
                  {it.done_today ? (
                    <Pill tone="ok">已完成</Pill>
                  ) : dm ? (
                    <Tag>{dm.label}</Tag>
                  ) : (
                    <Tag>{it.difficulty}</Tag>
                  )}
                </a>
              )
            })}
          </div>
        )}
      </div>
    </Widget>
  )
}
