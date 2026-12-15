import { api } from '../../api'
import { useShell } from '../../shell/context'
import type { ActivityItem } from '../../shell/live'
import { fmtDay, fmtTime } from './dates'

export type SnoozeChoice = '10m' | '1h' | 'tomorrow'

export const SNOOZE_CHOICES: { id: SnoozeChoice; label: string }[] = [
  { id: '10m', label: '10 分钟后' },
  { id: '1h', label: '1 小时后' },
  { id: 'tomorrow', label: '明天 9 点' },
]

/** Whether a notification is a reminder of one item (a merged "错过 N 条提醒" is not). */
export function canSnooze(a: Pick<ActivityItem, 'type' | 'link'>): boolean {
  return a.type === 'schedule.reminder' && !!a.link?.ref
}

/** Puts a delivered reminder off and tells the user when it will come back. */
export async function snoozeReminder(a: Pick<ActivityItem, 'title' | 'link'>, choice: SnoozeChoice, notify: (msg: string, isError?: boolean) => void) {
  try {
    const r = await api<{ at: string }>('/api/schedule/reminders/snooze', { method: 'POST', body: JSON.stringify({ link: a.link, title: a.title, for: choice }) })
    const at = new Date(r.at)
    notify(`将在${fmtDay(at)} ${fmtTime(at)} 再次提醒`)
  } catch (e: any) {
    notify('稍后提醒失败：' + e.message, true)
  }
}

/** Snooze buttons under a reminder in the notification center. */
export function SnoozeButtons({ a, onDone }: { a: ActivityItem; onDone?: () => void }) {
  const { notify } = useShell()
  return (
    <div className="flex flex-wrap items-center gap-1.5 pb-2 pl-11 pr-3 text-[11.5px]">
      <span className="text-muted-soft">稍后提醒</span>
      {SNOOZE_CHOICES.map((c) => (
        <button
          key={c.id}
          type="button"
          className="ui-btn ui-btn-sm h-6 px-2 text-[11.5px]"
          onClick={() => {
            void snoozeReminder(a, c.id, notify)
            onDone?.()
          }}
        >
          {c.label}
        </button>
      ))}
    </div>
  )
}
