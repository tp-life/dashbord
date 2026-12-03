import { useEffect, useMemo, useState } from 'react'
import { CalendarPlus, CheckCircle2, CornerDownLeft, Flag, FolderGit2, Hash, ListTodo, Loader2, Repeat2, SlidersHorizontal } from 'lucide-react'
import { useShell } from '../../shell/context'
import { planApi } from '../projects/api'
import {
  askNotificationPermission,
  NO_REMINDER,
  REPEAT_LABEL,
  reminderLabel,
  scheduleApi,
  TODO_PRIORITY_LABEL,
  todoApi,
  type EventInput,
  type TodoInput,
  type TodoList,
} from './api'
import { fmtDay, fmtTime, isPastDay, PAST_DAY_MSG, sameDay } from './dates'
import { hasTodoPrefix, parseQuick, parseQuickTodo, stripTodoPrefix, type QuickEvent, type QuickTodo } from './quickParse'

export type QuickMode = 'event' | 'todo'

export function quickToInput(q: QuickEvent): EventInput {
  return {
    title: q.title,
    description: '',
    start_at: q.start.toISOString(),
    end_at: q.end.toISOString(),
    all_day: q.allDay,
    location: '',
    remind_minutes: q.remind,
    repeat: q.repeat,
    repeat_until: null,
    note_id: '',
    project_id: '',
  }
}

export function quickToTodoInput(q: QuickTodo, defaults?: { listId?: string; projectId?: string }): TodoInput {
  return {
    list_id: q.listId || defaults?.listId || '',
    title: q.title,
    description: '',
    priority: q.priority,
    tags: q.tags,
    due_at: q.due ? q.due.toISOString() : null,
    all_day: q.allDay,
    remind_minutes: q.due ? q.remind : NO_REMINDER,
    repeat: q.repeat,
    repeat_until: null,
    note_id: '',
    project_id: defaults?.projectId || '',
  }
}

/** "明天 15:00–16:00" for a parsed or stored event. */
export function whenLabel(start: Date, end: Date, allDay: boolean, now = new Date()): string {
  if (allDay) {
    const last = new Date(end.getTime() - 1)
    return sameDay(start, last) ? `${fmtDay(start, now)} 全天` : `${fmtDay(start, now)} – ${fmtDay(last, now)}`
  }
  if (sameDay(start, end) || end.getTime() === start.getTime()) return `${fmtDay(start, now)} ${fmtTime(start)}${end > start ? '–' + fmtTime(end) : ''}`
  return `${fmtDay(start, now)} ${fmtTime(start)} – ${fmtDay(end, now)} ${fmtTime(end)}`
}

export function todoDueLabel(due: Date, allDay: boolean, now = new Date()): string {
  return allDay ? `${fmtDay(due, now)} 全天` : `${fmtDay(due, now)} ${fmtTime(due)}`
}

const PRIO_COLOR = ['', 'text-tone-info', 'text-tone-warn', 'text-tone-error']

/**
 * One-line natural-language entry for both calendar events and GTD todos.
 * Supports switching [日程 | 待办], auto-detects `todo ` / `待办 ` prefixes,
 * and allows routing project-bound items to either personal todos or project board tasks.
 */
export function QuickAdd({
  defaultMode = 'event',
  defaultListId = '',
  defaultProjectId = '',
  lists = [],
  projects = [],
  compact,
  onCreated,
  onDetail,
  onDetailTodo,
  autoFocus,
  placeholder,
}: {
  defaultMode?: QuickMode
  defaultListId?: string
  defaultProjectId?: string
  lists?: TodoList[]
  projects?: { id: string; name: string; archived?: boolean }[]
  compact?: boolean
  onCreated?: () => void
  onDetail?: (input: EventInput) => void
  onDetailTodo?: (input: TodoInput, asProjectTask?: boolean) => void
  autoFocus?: boolean
  placeholder?: string
}) {
  const { notify } = useShell()
  const [mode, setMode] = useState<QuickMode>(defaultMode)
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [projectId, setProjectId] = useState(defaultProjectId)
  const [asProjectTask, setAsProjectTask] = useState(false)

  useEffect(() => {
    if (!text.trim()) setMode(defaultMode)
  }, [defaultMode])

  useEffect(() => {
    setProjectId(defaultProjectId)
    if (!defaultProjectId) setAsProjectTask(false)
  }, [defaultProjectId])

  const effectiveMode: QuickMode = hasTodoPrefix(text) ? 'todo' : mode

  const parsedEvent = useMemo(() => (effectiveMode === 'event' && text.trim() ? parseQuick(text) : null), [effectiveMode, text])
  const parsedTodo = useMemo(() => (effectiveMode === 'todo' && text.trim() ? parseQuickTodo(text, lists) : null), [effectiveMode, text, lists])
  const pastEvent = !!parsedEvent && isPastDay(parsedEvent.start)

  const activeProjects = useMemo(() => projects.filter((p) => !p.archived || p.id === projectId), [projects, projectId])

  const submit = async () => {
    if (busy) return
    if (effectiveMode === 'event') {
      if (!parsedEvent) return
      if (pastEvent) return notify(PAST_DAY_MSG, true)
      setBusy(true)
      try {
        if (parsedEvent.remind >= 0) askNotificationPermission()
        await scheduleApi.create(quickToInput(parsedEvent))
        notify(`已添加日程：${parsedEvent.title}（${whenLabel(parsedEvent.start, parsedEvent.end, parsedEvent.allDay)}）`)
        setText('')
        onCreated?.()
      } catch (e: any) {
        notify('添加日程失败：' + e.message, true)
      } finally {
        setBusy(false)
      }
      return
    }

    if (!parsedTodo) return
    setBusy(true)
    try {
      if (parsedTodo.due && parsedTodo.remind >= 0) askNotificationPermission()
      if (projectId && asProjectTask) {
        const t = await planApi.createTask(projectId, {
          title: parsedTodo.title,
          description: '',
          status: 'todo',
          priority: parsedTodo.priority,
          milestone_id: '',
          due_at: parsedTodo.due ? parsedTodo.due.toISOString() : null,
          all_day: parsedTodo.allDay,
          remind_minutes: parsedTodo.due ? parsedTodo.remind : NO_REMINDER,
        })
        notify(`已添加项目任务 #${t.number}：${t.title}`)
      } else {
        const input = quickToTodoInput(parsedTodo, { listId: defaultListId, projectId })
        await todoApi.create(input)
        notify(`已添加待办：${parsedTodo.title}${parsedTodo.due ? `（${todoDueLabel(parsedTodo.due, parsedTodo.allDay)}）` : '（收集箱）'}`)
      }
      setText('')
      onCreated?.()
    } catch (e: any) {
      notify('添加待办失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const openFullForm = () => {
    if (effectiveMode === 'todo' && onDetailTodo) {
      const input: TodoInput = parsedTodo
        ? quickToTodoInput(parsedTodo, { listId: defaultListId, projectId })
        : {
            list_id: defaultListId,
            title: stripTodoPrefix(text).trim(),
            description: '',
            priority: 0,
            tags: [],
            due_at: null,
            all_day: true,
            remind_minutes: NO_REMINDER,
            repeat: 'none',
            repeat_until: null,
            note_id: '',
            project_id: projectId,
          }
      onDetailTodo(input, !!projectId && asProjectTask)
      setText('')
      return
    }
    if (onDetail) {
      const base = parsedEvent ? quickToInput(parsedEvent) : undefined
      onDetail(base || quickToInput({ title: '', start: nextHalfHour(), end: new Date(nextHalfHour().getTime() + 3600000), allDay: false, repeat: 'none', remind: 10, matched: [] }))
      setText('')
    }
  }

  return (
    <div>
      <div className="flex flex-wrap items-center gap-1.5">
        <div className="inline-flex shrink-0 items-center rounded-md border border-hairline bg-surface p-0.5 text-[12px]" role="tablist" aria-label="快速录入类型">
          <button
            type="button"
            role="tab"
            aria-selected={effectiveMode === 'event'}
            onClick={() => {
              if (hasTodoPrefix(text)) setText(stripTodoPrefix(text))
              setMode('event')
            }}
            className={`inline-flex items-center gap-1 rounded-[5px] px-2 py-1 font-medium transition-colors ${
              effectiveMode === 'event' ? 'bg-canvas text-ink shadow-xs' : 'text-muted hover:text-ink'
            }`}
          >
            <CalendarPlus className="h-3.5 w-3.5" />
            日程
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={effectiveMode === 'todo'}
            onClick={() => setMode('todo')}
            className={`inline-flex items-center gap-1 rounded-[5px] px-2 py-1 font-medium transition-colors ${
              effectiveMode === 'todo' ? 'bg-canvas text-ink shadow-xs' : 'text-muted hover:text-ink'
            }`}
          >
            <ListTodo className="h-3.5 w-3.5" />
            待办
          </button>
        </div>

        <div className="relative flex min-w-[200px] flex-1 items-center gap-1.5">
          <input
            value={text}
            autoFocus={autoFocus}
            onChange={(e) => {
              const v = e.target.value
              setText(v)
              if (hasTodoPrefix(v) && mode !== 'todo') setMode('todo')
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                e.preventDefault()
                void submit()
              }
            }}
            placeholder={
              placeholder ||
              (effectiveMode === 'todo'
                ? '快速添加待办：买咖啡 / 周五 交周报 !高 #工作 / 每天 背单词'
                : '快速添加：明天 15:00 周会 / 输入「待办 」直达待办')
            }
            aria-label={effectiveMode === 'todo' ? '快速添加待办' : '快速添加日程'}
            className="ui-input pr-9"
          />
          <span className="pointer-events-none absolute right-2.5 text-muted-soft">{busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <CornerDownLeft className="h-3.5 w-3.5" />}</span>
        </div>

        {effectiveMode === 'todo' && !compact && activeProjects.length > 0 && (
          <div className="flex shrink-0 items-center gap-1.5">
            <select
              value={projectId}
              onChange={(e) => {
                setProjectId(e.target.value)
                if (!e.target.value) setAsProjectTask(false)
              }}
              aria-label="关联项目"
              className="ui-select h-8 w-32 text-[12px]"
            >
              <option value="">不关联项目</option>
              {activeProjects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
            {projectId && (
              <div className="inline-flex shrink-0 items-center rounded-md border border-hairline bg-surface p-0.5 text-[11.5px]">
                <button
                  type="button"
                  onClick={() => setAsProjectTask(false)}
                  className={`rounded-[4px] px-2 py-1 ${!asProjectTask ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
                >
                  个人待办
                </button>
                <button
                  type="button"
                  onClick={() => setAsProjectTask(true)}
                  className={`rounded-[4px] px-2 py-1 ${asProjectTask ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
                >
                  项目任务
                </button>
              </div>
            )}
          </div>
        )}

        {(onDetail || onDetailTodo) && (
          <button
            type="button"
            className="ui-icon-btn shrink-0"
            aria-label={effectiveMode === 'todo' ? '填写完整待办' : '填写完整日程'}
            title={effectiveMode === 'todo' ? '填写完整待办' : '填写完整日程'}
            onClick={openFullForm}
          >
            <SlidersHorizontal className="h-4 w-4" />
          </button>
        )}
      </div>

      <div className="mt-1.5 flex min-h-[18px] flex-wrap items-center gap-x-2 gap-y-1 text-[12px] text-muted" aria-live="polite">
        {effectiveMode === 'event' ? (
          parsedEvent ? (
            <>
              <span className="font-medium text-ink">{parsedEvent.title}</span>
              <span className={pastEvent ? 'text-tone-error' : ''}>{whenLabel(parsedEvent.start, parsedEvent.end, parsedEvent.allDay)}</span>
              {pastEvent && <span className="text-tone-error">· 不能添加过去的日期</span>}
              {parsedEvent.repeat !== 'none' && (
                <span className="inline-flex items-center gap-1">
                  <Repeat2 className="h-3 w-3" />
                  {REPEAT_LABEL[parsedEvent.repeat]}
                </span>
              )}
              <span className="text-muted-soft">{reminderLabel(parsedEvent.remind, parsedEvent.allDay)}</span>
            </>
          ) : text.trim() ? (
            <span className="text-tone-warn">还缺标题，例如「明天 15:00 周会」</span>
          ) : (
            <span className="text-muted-soft">支持「今天/明天/周五/12月3日」「下午3点半」「1小时」「每周一」，或输入「待办 」快记待办</span>
          )
        ) : parsedTodo ? (
          <>
            <span className="inline-flex items-center gap-1 font-medium text-ink">
              <CheckCircle2 className="h-3.5 w-3.5 text-[var(--cal-todo-solid)]" />
              {parsedTodo.title}
            </span>
            <span>{parsedTodo.due ? todoDueLabel(parsedTodo.due, parsedTodo.allDay) : '收集箱 · 无日期'}</span>
            {parsedTodo.priority > 0 && (
              <span className={`inline-flex items-center gap-0.5 font-medium ${PRIO_COLOR[parsedTodo.priority]}`}>
                <Flag className="h-3 w-3" />
                {TODO_PRIORITY_LABEL[parsedTodo.priority]}优
              </span>
            )}
            {parsedTodo.listName && (
              <span className="inline-flex items-center gap-0.5 rounded-sm bg-surface-strong px-1.5 text-[11px] text-ink">
                <Hash className="h-2.5 w-2.5" />
                {parsedTodo.listName}
              </span>
            )}
            {parsedTodo.tags.map((tg) => (
              <span key={tg} className="rounded-sm bg-surface-sunken px-1.5 text-[11px] text-muted">
                #{tg}
              </span>
            ))}
            {parsedTodo.repeat !== 'none' && (
              <span className="inline-flex items-center gap-1">
                <Repeat2 className="h-3 w-3" />
                {REPEAT_LABEL[parsedTodo.repeat]}
              </span>
            )}
            {parsedTodo.due && <span className="text-muted-soft">{reminderLabel(parsedTodo.remind, parsedTodo.allDay)}</span>}
            {projectId && (
              <span className="inline-flex items-center gap-1 rounded-sm bg-primary-soft px-1.5 text-[11px] font-medium text-primary-ink">
                <FolderGit2 className="h-3 w-3" />
                {asProjectTask ? '落入项目看板任务' : '个人待办（关联项目）'}
              </span>
            )}
          </>
        ) : text.trim() ? (
          <span className="text-tone-warn">还缺待办标题</span>
        ) : (
          <span className="text-muted-soft">无日期自动落入收集箱 · 支持「!高/!中/!低」「#清单/标签」「明天 15:00」「每周一」</span>
        )}
      </div>
    </div>
  )
}

export function nextHalfHour(from = new Date()): Date {
  const d = new Date(from)
  d.setSeconds(0, 0)
  d.setMinutes(d.getMinutes() < 30 ? 30 : 60)
  return d
}
