import type { ReactNode } from 'react'
import { CalendarDays, CalendarRange } from 'lucide-react'
import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import { isPastDay, parseQuick } from '@workbench/ui/datetime'
import { PAST_DAY_MSG } from './dates'
import type { ProjectPanelPayload } from '@workbench-modules/projects/contract'
import type { ScheduleFrontendCapabilities as Caps, ScheduleEventInfo, ScheduleOccurrenceInfo } from './contract'

/*
 * 日程's frontend registration (Phase 3C): the capabilities other modules call instead of importing
 * schedule (events for note chips, the editors, reminder labels), the calendar block in notes and
 * its slash commands, and the project panels. Heavy pieces load on first use.
 */

const api = () => import('./api')
const CalendarNoteBlock = lazyComponent(() => import('./NoteCalendar').then((m) => m.CalendarNoteBlock))
const ProjectUpcomingPanel = lazyComponent(() => import('./ProjectPanels').then((m) => m.ProjectUpcomingPanel))
const ProjectTodosPanel = lazyComponent(() => import('./ProjectPanels').then((m) => m.ProjectTodosPanel))

type CalendarView = 'week' | 'month' | 'upcoming'
const VIEWS: { view: CalendarView; title: string; hint: string; keywords: string; icon: typeof CalendarDays }[] = [
  { view: 'week', title: '日历 · 本周', hint: '实时显示本周日程', keywords: 'calendar week rl bz 日历 本周 周视图', icon: CalendarRange },
  { view: 'month', title: '日历 · 本月', hint: '月历格子', keywords: 'calendar month rl by 日历 本月 月视图 月历', icon: CalendarDays },
  { view: 'upcoming', title: '日历 · 未来 7 天', hint: '只列有安排的日子', keywords: 'calendar agenda upcoming rl wl 日历 未来 议程', icon: CalendarDays },
]

/** Resolves when a chromeless modal rendered by `render` closes, with whatever it reported. */
function modalResult<T>(ctx: WorkbenchModuleContext, title: string, empty: T, render: (done: (v: T) => void, close: () => void) => ReactNode): Promise<T> {
  return new Promise<T>((resolve) => {
    let result = empty
    ctx.ui.openModal({
      title,
      chromeless: true,
      onClose: () => resolve(result),
      render: ({ close }) =>
        render(
          (v) => {
            result = v
          },
          close,
        ),
    })
  })
}

export function setupSchedule(ctx: WorkbenchModuleContext): CleanupFn {
  const provide = <K extends keyof Caps>(id: K, fn: (req: Caps[K]['req']) => Caps[K]['res'] | Promise<Caps[K]['res']>) =>
    ctx.capabilities.provide<Caps[K]['req'], Caps[K]['res']>(id, fn as any)

  const openEventEditor = async (req: Caps['schedule.open_event_editor.v1']['req']) => {
    const [{ scheduleApi }, { EventDialog }] = await Promise.all([api(), import('./EventDialog')])
    const event = req.event_id ? await scheduleApi.get(req.event_id) : null
    const d = req.draft || {}
    const start = d.start_at ? new Date(d.start_at) : new Date(Date.now() + 3600_000)
    const initial = event
      ? undefined
      : {
          title: d.title || '',
          description: d.description || '',
          start_at: start.toISOString(),
          end_at: d.end_at || new Date(start.getTime() + 3600_000).toISOString(),
          all_day: !!d.all_day,
          location: '',
          remind_minutes: 10,
          repeat: 'none' as const,
          repeat_until: null,
          note_id: d.note_id || '',
          project_id: d.project_id || '',
        }
    return modalResult<{ saved: boolean }>(ctx, '编辑日程', { saved: false }, (done, close) => (
      <EventDialog
        event={event}
        initial={initial}
        onClose={close}
        onSaved={() => {
          done({ saved: true })
          close()
        }}
      />
    ))
  }

  const openTodoEditor = async (todoId: string) => {
    const [{ todoApi }, { TodoDialog, PromoteTodoDialog }] = await Promise.all([api(), import('./TodoDialog')])
    const [todo, lists] = await Promise.all([todoApi.get(todoId), todoApi.lists().then((r) => r.lists, () => [])])
    return modalResult<{ saved: boolean }>(ctx, '编辑待办', { saved: false }, (done, close) => (
      <TodoDialog
        todo={todo}
        lists={lists}
        onClose={close}
        onSaved={() => {
          done({ saved: true })
          close()
        }}
        onPromote={(td) => {
          close()
          ctx.ui.openModal({ title: '转入看板', chromeless: true, render: ({ close: c2 }) => <PromoteTodoDialog todo={td} onClose={c2} onPromoted={c2} /> })
        }}
      />
    ))
  }

  const cleanups: CleanupFn[] = [
    provide('schedule.get_event.v1', async ({ id }) => {
      const { scheduleApi } = await api()
      return (await scheduleApi.get(id).catch((e: any) => (e?.status === 404 ? null : Promise.reject(e)))) as ScheduleEventInfo | null
    }),
    provide('schedule.upcoming.v1', async ({ days }) => {
      const { scheduleApi } = await api()
      return (await scheduleApi.upcoming(days || 60)) as ScheduleOccurrenceInfo[]
    }),
    provide('schedule.quick_create_event.v1', async ({ text, note_id }) => {
      const parsed = parseQuick(String(text || '').trim())
      if (!parsed || !parsed.title) throw new Error('请包含时间与标题，例如「明天 15:00 评审会」')
      if (isPastDay(parsed.start)) throw new Error(PAST_DAY_MSG)
      const [{ scheduleApi }, { quickToInput }] = await Promise.all([api(), import('./QuickAdd')])
      return (await scheduleApi.create({ ...quickToInput(parsed), note_id: note_id || '' })) as ScheduleEventInfo
    }),
    provide('schedule.open_event_editor.v1', openEventEditor),
    provide('schedule.open_occurrence.v1', async ({ occurrence }) => {
      const { openOccurrence } = await api()
      let res: Promise<{ saved: boolean }> = Promise.resolve({ saved: false })
      openOccurrence(
        occurrence as any,
        (o) => {
          res = openEventEditor({ event_id: o.id })
        },
        (o) => {
          if (o.ref) res = openTodoEditor(o.ref)
        },
      )
      return res
    }),
    provide('schedule.open_todo_editor.v1', ({ todo_id }) => openTodoEditor(todo_id)),
    provide('schedule.promote_todo.v1', async ({ todo_id }) => {
      const [{ todoApi }, { PromoteTodoDialog }] = await Promise.all([api(), import('./TodoDialog')])
      const todo = await todoApi.get(todo_id)
      return modalResult<{ promoted: boolean }>(ctx, '转入看板', { promoted: false }, (done, close) => (
        <PromoteTodoDialog
          todo={todo}
          onClose={close}
          onPromoted={() => {
            done({ promoted: true })
            close()
          }}
        />
      ))
    }),
    provide('schedule.reminder_options.v1', async () => {
      const [{ REMIND_ALLDAY, REMIND_TIMED, remindOption }, { loadScheduleSettings }] = await Promise.all([import('./EventDialog'), import('./settings')])
      await loadScheduleSettings()
      return {
        timed: REMIND_TIMED.map((m) => ({ minutes: m, label: remindOption(m, false) })),
        all_day: REMIND_ALLDAY.map((m) => ({ minutes: m, label: remindOption(m, true) })),
      }
    }),

    // ---------------------------------------------------------------- notes: the calendar block
    ctx.slots.contributeBlock<{ view: CalendarView }>({
      id: 'schedule.calendar',
      contributorId: 'schedule',
      target: 'notes.content.block',
      dataAttr: 'data-calendar',
      parseAttrs: (raw) => (['week', 'month', 'upcoming'].includes(raw['data-calendar']) ? { view: raw['data-calendar'] as CalendarView } : null),
      serializeAttrs: (a) => ({ 'data-calendar': a.view }),
      serializeMarkdown: (a) => `<div data-calendar="${a.view}"></div>`,
      render: CalendarNoteBlock,
      fallbackText: () => '日历视图（日程未开启）',
    }),
    ...VIEWS.map((v) =>
      ctx.slots.contributeSlash({
        id: `schedule.calendar-${v.view}`,
        contributorId: 'schedule',
        target: 'notes.editor.slash',
        title: v.title,
        hint: v.hint,
        icon: v.icon,
        keywords: v.keywords,
        group: '日程与时间',
        run: (ins) => ins.insertBlock('data-calendar', { view: v.view }),
      }),
    ),
    // The toolbar's 日历 button: pick a view, then insert.
    ctx.slots.contributeSlash({
      id: 'schedule.calendar-pick',
      contributorId: 'schedule',
      target: 'notes.editor.slash',
      title: '日历视图…',
      hint: '插入实时显示日程的日历（本周 / 本月 / 未来 7 天）',
      icon: CalendarDays,
      keywords: 'calendar rl 日历 视图',
      group: '日程与时间',
      toolbarLabel: '日历',
      run: (ins) =>
        ins.openPopover(({ close }) => (
          <div className="w-[200px]">
            <div className="px-1 pb-1 text-[11px] text-muted-soft">插入日历视图（实时显示日程）</div>
            {VIEWS.map((v) => (
              <button
                key={v.view}
                type="button"
                className="flex w-full flex-col rounded-md px-2 py-1.5 text-left hover:bg-surface-strong"
                onClick={() => {
                  ins.insertBlock('data-calendar', { view: v.view })
                  close()
                }}
              >
                <span className="text-[13px] text-ink">{v.title.replace('日历 · ', '')}</span>
                <span className="text-[11px] text-muted">{v.hint}</span>
              </button>
            ))}
          </div>
        )),
    }),

    // ---------------------------------------------------------------- projects: 近期安排, linked todos
    ctx.slots.contributePanel<ProjectPanelPayload>({
      id: 'schedule.project-upcoming',
      contributorId: 'schedule',
      target: 'projects.overview.sections',
      title: '近期安排',
      order: 10,
      render: ProjectUpcomingPanel,
    }),
    ctx.slots.contributePanel<ProjectPanelPayload>({
      id: 'schedule.project-todos',
      contributorId: 'schedule',
      target: 'projects.plan.sections',
      title: '关联的个人待办',
      order: 10,
      render: ProjectTodosPanel,
    }),
  ]
  return () => cleanups.forEach((fn) => fn())
}
