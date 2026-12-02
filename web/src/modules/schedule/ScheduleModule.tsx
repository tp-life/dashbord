import { useCallback, useEffect, useMemo, useState } from 'react'
import { CalendarDays, CalendarRange, ChevronLeft, ChevronRight, List, Plus } from 'lucide-react'
import { initialTab, readHash, writeHash } from '../../shell/hash'
import { PanelSettingsFooter, ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { useRegisterCommands, useShell, type CommandItem } from '../../shell/context'
import { OPEN_REF_EVENT, openLink, useLiveEvent } from '../../shell/live'
import { openOccurrence, scheduleApi, type EventInput, type Occurrence, type ScheduleEvent } from './api'
import { addDays, addMinutes, fmtTime, startOfDay, startOfMonth, startOfWeek, isPastDay, PAST_DAY_MSG } from './dates'
import { EventDialog } from './EventDialog'
import { nextHalfHour, QuickAdd, whenLabel } from './QuickAdd'
import { AgendaView, KIND_COLOR, KIND_LABEL, kindOf, MonthView, WeekView, type ViewProps } from './views'

export type ScheduleTab = 'agenda' | 'month' | 'week'
const VALID_TABS: readonly ScheduleTab[] = ['agenda', 'month', 'week']

const NAV: NavItem<ScheduleTab>[] = [
  { id: 'agenda', label: '日程列表', icon: List },
  { id: 'week', label: '周视图', icon: CalendarRange },
  { id: 'month', label: '月视图', icon: CalendarDays },
]

function range(tab: ScheduleTab, anchor: Date): [Date, Date] {
  if (tab === 'month') {
    const first = startOfWeek(startOfMonth(anchor))
    return [first, addDays(first, 42)]
  }
  if (tab === 'week') {
    const first = startOfWeek(anchor)
    return [first, addDays(first, 7)]
  }
  const from = startOfDay(anchor)
  return [from, addDays(from, 30)]
}

function blankInput(start: Date, allDay = false): EventInput {
  return {
    title: '',
    description: '',
    start_at: start.toISOString(),
    end_at: (allDay ? addDays(startOfDay(start), 1) : addMinutes(start, 60)).toISOString(),
    all_day: allDay,
    location: '',
    remind_minutes: allDay ? -1 : 10,
    repeat: 'none',
    repeat_until: null,
    note_id: '',
    project_id: '',
  }
}

export type DialogState = { event?: ScheduleEvent; initial?: EventInput } | null

/** "日程" module: agenda, week and month views with quick add and reminders. */
export function ScheduleModule({ active }: { active: boolean }) {
  const { notify } = useShell()
  const [tab, setTabState] = useState<ScheduleTab>(() => initialTab('schedule', VALID_TABS, 'agenda'))
  const setTab = useCallback((t: ScheduleTab) => {
    setTabState(t)
    writeHash('schedule', t)
  }, [])
  useEffect(() => {
    if (!active) return
    const h = readHash()
    if (h.module === 'schedule' && h.tab !== tab && VALID_TABS.includes(h.tab as ScheduleTab)) {
      setTabState(h.tab as ScheduleTab)
      return
    }
    writeHash('schedule', tab)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, tab])
  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'schedule' && VALID_TABS.includes(h.tab as ScheduleTab)) setTabState(h.tab as ScheduleTab)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  const [anchor, setAnchor] = useState(() => new Date())
  const [items, setItems] = useState<Occurrence[] | null>(null)
  const [dialog, setDialog] = useState<DialogState>(null)
  const [from, to] = useMemo(() => range(tab, anchor), [tab, anchor])

  const load = useCallback(async () => {
    try {
      setItems(await scheduleApi.occurrences(from, to))
    } catch (e: any) {
      setItems((prev) => prev ?? [])
      notify('读取日程失败：' + e.message, true)
    }
  }, [from, to, notify])
  useEffect(() => {
    if (active) load()
  }, [active, load])
  useLiveEvent((m) => {
    if (active && (m.type === 'schedule.changed' || m.type === 'reset')) load()
  })

  // Opening a schedule reminder notification jumps straight to the event detail dialog.
  useEffect(() => {
    const onRef = (e: Event) => {
      const d = (e as CustomEvent).detail
      if (d?.module !== 'schedule' || !d?.ref) return
      scheduleApi
        .get(String(d.ref))
        .then((ev) => setDialog({ event: ev }))
        .catch(() => {})
    }
    window.addEventListener(OPEN_REF_EVENT, onRef)
    return () => window.removeEventListener(OPEN_REF_EVENT, onRef)
  }, [])

  const openNew = useCallback((initial?: EventInput) => setDialog({ initial: initial || blankInput(nextHalfHour()) }), [])
  const commands = useMemo<CommandItem[]>(() => [{ id: 'schedule.new', category: '日程', title: '新建日程', icon: Plus, module: 'schedule', run: () => openNew() }], [openNew])
  useRegisterCommands('schedule', commands)

  if (!active) return null

  const step = (dir: number) => {
    if (tab === 'month') setAnchor((a) => new Date(a.getFullYear(), a.getMonth() + dir, 1))
    else if (tab === 'week') setAnchor((a) => addDays(a, 7 * dir))
    else setAnchor((a) => addDays(a, 30 * dir))
  }
  const title =
    tab === 'month' ? `${anchor.getFullYear()}年${anchor.getMonth() + 1}月` : `${from.getMonth() + 1}月${from.getDate()}日 – ${addDays(to, -1).getMonth() + 1}月${addDays(to, -1).getDate()}日`

  const viewProps: ViewProps = {
    anchor,
    items: items || [],
    onOpen: (o) => openOccurrence(o, (e) => setDialog({ event: e })),
    onCreateAt: (start, dayOnly) => {
      if (isPastDay(start)) return notify(PAST_DAY_MSG, true)
      openNew(blankInput(dayOnly ? new Date(start.getFullYear(), start.getMonth(), start.getDate(), 9) : start))
    },
  }

  return (
    <ShellLayout
      actions={
        <button type="button" onClick={() => openNew()} className="ui-btn ui-btn-primary w-full">
          <Plus className="h-3.5 w-3.5" /> 新建日程
        </button>
      }
      nav={
        <>
          <SidebarNav items={NAV} active={tab} onSelect={setTab} />
          <TodayMini onOpen={(o) => openOccurrence(o, (e) => setDialog({ event: e }))} />
        </>
      }
      footer={<PanelSettingsFooter label="到点提醒写入通知中心" />}
    >
      <div className="ui-vivid space-y-5">
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div>
            <h1 className="text-2xl">日程</h1>
            <p className="mt-1 text-[13px] text-muted">提醒到点会写入通知中心，并在浏览器允许时弹出系统通知。</p>
          </div>
          <div className="flex items-center gap-1.5">
            <button type="button" className="ui-icon-btn" aria-label="上一段" onClick={() => step(-1)}>
              <ChevronLeft className="h-4 w-4" />
            </button>
            <button type="button" className="ui-btn" onClick={() => setAnchor(new Date())}>
              今天
            </button>
            <button type="button" className="ui-icon-btn" aria-label="下一段" onClick={() => step(1)}>
              <ChevronRight className="h-4 w-4" />
            </button>
            <span className="ml-2 min-w-[150px] font-mono text-[14px] font-semibold tabular-nums text-ink">{title}</span>
          </div>
        </div>
        <div className="ui-card p-4">
          <QuickAdd onCreated={load} onDetail={(input) => openNew(input)} />
        </div>
        <div className="-mt-2 flex items-center gap-4 px-1 text-[12px] text-muted">
          {(Object.keys(KIND_COLOR) as (keyof typeof KIND_COLOR)[]).map((k) => (
            <span key={k} className="inline-flex items-center gap-1.5">
              <span className={`h-2 w-2 rounded-full ${KIND_COLOR[k].solid}`} />
              {KIND_LABEL[k]}
            </span>
          ))}
        </div>
        {items === null ? (
          <div className="ui-card space-y-3 p-5" aria-busy="true">
            {Array.from({ length: 4 }, (_, i) => (
              <div key={i} className="ui-skeleton h-4" style={{ width: `${70 - i * 10}%` }} />
            ))}
          </div>
        ) : tab === 'month' ? (
          <MonthView {...viewProps} />
        ) : tab === 'week' ? (
          <WeekView {...viewProps} />
        ) : (
          <AgendaView {...viewProps} />
        )}
      </div>
      {dialog && <EventDialog event={dialog.event} initial={dialog.initial} onClose={() => setDialog(null)} onSaved={load} />}
    </ShellLayout>
  )
}

/** Today's occurrences in the module panel. */
function TodayMini({ onOpen }: { onOpen: (o: Occurrence) => void }) {
  const [list, setList] = useState<Occurrence[]>([])
  const load = useCallback(() => {
    scheduleApi.upcoming(1).then(setList, () => {})
  }, [])
  useEffect(load, [load])
  useLiveEvent((m) => {
    if (m.type === 'schedule.changed') load()
  })
  return (
    <div>
      <div className="ui-eyebrow px-2.5 pb-1.5 pt-4">今天</div>
      {list.length === 0 ? (
        <div className="px-2.5 text-[12px] text-muted-soft">今天没有日程</div>
      ) : (
        list.map((o) => (
          <button key={o.id + o.start} type="button" onClick={() => onOpen(o)} className="flex w-full items-center gap-2 rounded-md px-2.5 py-1 text-left text-[12px] hover:bg-surface-strong/70">
            <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${KIND_COLOR[kindOf(o)].solid}`} />
            <span className="w-10 shrink-0 font-mono tabular-nums text-muted">{o.all_day ? '全天' : fmtTime(new Date(o.start))}</span>
            <span className="truncate text-body">{o.title}</span>
          </button>
        ))
      )}
    </div>
  )
}

/** Shows a clickable toast and a browser notification for every reminder pushed over the live stream. */
export function ScheduleReminders() {
  const { notify } = useShell()
  useLiveEvent((m) => {
    if (m.type !== 'schedule.reminder' || !m.activity) return
    const a = m.activity
    const link = a.link || { module: 'schedule', tab: 'agenda' }
    notify(`${a.title}${a.detail ? ' · ' + a.detail : ''}`, { link, actionLabel: '查看日程' })
    try {
      if ('Notification' in window && Notification.permission === 'granted') {
        // The tag collapses duplicates when several dashbord tabs are open.
        const n = new Notification(a.title.replace(/^日程提醒：/, ''), { body: a.detail || '', tag: `dashbord-reminder-${a.seq}` })
        n.onclick = () => {
          window.focus()
          openLink(link)
          n.close()
        }
      }
    } catch {
      // ignore
    }
  })
  return null
}

export { whenLabel }
