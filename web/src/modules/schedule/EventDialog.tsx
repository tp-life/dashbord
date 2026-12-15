import { api } from '../../api'
import { useEffect, useState } from 'react'
import { ExternalLink, FilePlus2, Loader2, Trash2 } from 'lucide-react'
import { Dialog, Field, Switch } from '../../ui/forms'
import { useShell } from '../../shell/context'
import { notesApi, noteTitle, openNote, type Note } from '../notes/api'
import { askNotificationPermission, NO_REMINDER, repeatText, scheduleApi, type EventInput, type Occurrence, type RepeatScope, type ScheduleEvent } from './api'
import { addDays, fromInputs, toDateInput, toTimeInput, isPastDay, PAST_DAY_MSG, sameDay } from './dates'
import { RepeatDetails, RepeatSelect, shiftDays, type RepeatForm } from './RepeatField'
import { RepeatScopeDialog } from './RepeatScopeDialog'
import { allDayRemindTime, useScheduleSettings } from './settings'

export const REMIND_TIMED = [NO_REMINDER, 0, 5, 10, 15, 30, 60, 120, 1440]
export const REMIND_ALLDAY = [NO_REMINDER, 0, 1440, 2880, 10080]

/** For all-day items the label contains the time from 设置 › 日程 (see allDayRemindTime). */
export function remindOption(min: number, allDay: boolean): string {
  if (min < 0) return '不提醒'
  if (allDay && min % 1440 === 0) return `${min ? `提前 ${min / 1440} 天` : '当天'} · ${allDayRemindTime()}`
  if (min === 0) return '开始时'
  if (min % 1440 === 0) return `提前 ${min / 1440} 天`
  if (min % 60 === 0) return `提前 ${min / 60} 小时`
  return `提前 ${min} 分钟`
}

interface Form extends RepeatForm {
  title: string
  allDay: boolean
  startDate: string
  startTime: string
  endDate: string
  endTime: string
  remind: number
  location: string
  description: string
  noteId: string
  projectId: string
}

function toForm(e: EventInput): Form {
  const s = new Date(e.start_at)
  let en = new Date(e.end_at)
  if (e.all_day) en = addDays(en, -1) // stored end is exclusive
  return {
    title: e.title,
    allDay: e.all_day,
    startDate: toDateInput(s),
    startTime: toTimeInput(s),
    endDate: toDateInput(en < s ? s : en),
    endTime: toTimeInput(e.all_day ? s : en),
    repeat: e.repeat,
    interval: e.repeat_interval || 1,
    days: e.repeat_days || [],
    until: e.repeat_until ? toDateInput(new Date(e.repeat_until)) : '',
    remind: e.remind_minutes,
    location: e.location,
    description: e.description,
    noteId: e.note_id,
    projectId: e.project_id || '',
  }
}

/** Moves the start and keeps the duration by shifting the end along. */
function withStart(f: Form, date: string, time: string): Form {
  const next = { ...f, startDate: date, startTime: time, days: shiftDays(f.days, fromInputs(f.startDate), fromInputs(date)) }
  const t = (v: string) => (f.allDay ? undefined : v)
  const oldStart = fromInputs(f.startDate, t(f.startTime))
  const oldEnd = fromInputs(f.endDate, t(f.endTime))
  const start = fromInputs(date, t(time))
  if (!oldStart || !oldEnd || !start || oldEnd < oldStart) return next
  // Count all-day spans in days so a DST change cannot move the last day.
  const end = f.allDay ? addDays(start, Math.round((oldEnd.getTime() - oldStart.getTime()) / 86400000)) : new Date(start.getTime() + oldEnd.getTime() - oldStart.getTime())
  return { ...next, endDate: toDateInput(end), endTime: f.allDay ? f.endTime : toTimeInput(end) }
}

/** `orig` is the stored start of an edited event: a past event may stay on its own day. */
function fromForm(f: Form, orig?: Date): EventInput | string {
  if (!f.title.trim()) return '请填写标题'
  let start = fromInputs(f.startDate, f.allDay ? undefined : f.startTime)
  let end = fromInputs(f.endDate || f.startDate, f.allDay ? undefined : f.endTime || f.startTime)
  if (!start || !end) return '请填写有效的日期和时间'
  if (f.allDay) end = addDays(end, 1)
  if (end < start) return '结束时间不能早于开始时间'
  if (isPastDay(start) && !(orig && sameDay(orig, start))) return PAST_DAY_MSG
  let until: Date | null = null
  if (f.repeat !== 'none' && f.until) {
    until = fromInputs(f.until)
    if (!until) return '重复截止日期无效'
    until = new Date(until.getFullYear(), until.getMonth(), until.getDate(), 23, 59, 59)
    if (until < start) return '重复截止日期早于开始时间'
  }
  start = start!
  return {
    title: f.title.trim(),
    description: f.description,
    start_at: start.toISOString(),
    end_at: end.toISOString(),
    all_day: f.allDay,
    location: f.location.trim(),
    remind_minutes: f.remind,
    repeat: f.repeat,
    repeat_interval: f.interval || 1,
    repeat_days: f.days,
    repeat_until: until ? until.toISOString() : null,
    note_id: f.noteId,
    project_id: f.projectId,
  }
}

/** An event as shown by the form: an occurrence of a repeating event is edited at its own time. */
function atOccurrence(e: ScheduleEvent): ScheduleEvent {
  const o = e as Occurrence
  return o.start && o.end ? { ...e, start_at: o.start, end_at: o.end } : e
}

/** Create / edit an event. `event` set = edit; pass an Occurrence to edit just one repeat of it. */
export function EventDialog({ event: stored, initial, onClose, onSaved }: { event?: ScheduleEvent | null; initial?: EventInput; onClose: () => void; onSaved: () => void }) {
  const { notify, confirm } = useShell()
  const event = stored ? atOccurrence(stored) : null
  const [form, setForm] = useState<Form>(() => toForm(event || initial!))
  const [notes, setNotes] = useState<Note[] | null>(null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const set = <K extends keyof Form>(k: K, v: Form[K]) => setForm((f) => ({ ...f, [k]: v }))

  const [projects, setProjects] = useState<{ id: string; name: string; archived: boolean }[] | null>(null)
  useEffect(() => {
    notesApi.list().then(setNotes, () => setNotes([]))
    api<{ id: string; name: string; archived: boolean }[]>('/api/projects-hub').then(setProjects, () => setProjects([]))
  }, [])

  // Repeating: the occurrence being edited, and the pending question which ones to change.
  const date = event && event.repeat !== 'none' ? (event as Occurrence).date : undefined
  const [asking, setAsking] = useState<{ action: 'edit'; input: EventInput } | { action: 'delete' } | null>(null)
  const [orig] = useState(form)
  const ruleChanged = form.repeat !== orig.repeat || form.interval !== orig.interval || form.until !== orig.until || form.days.join() !== orig.days.join()
  // Moving the start moves its weekday along; that alone still makes sense for a single occurrence.
  const daysMoved = form.days.join() === shiftDays(orig.days, fromInputs(orig.startDate), fromInputs(form.startDate)).join()
  const singleOk = !ruleChanged || (daysMoved && form.repeat === orig.repeat && form.interval === orig.interval && form.until === orig.until)

  const save = async () => {
    const input = fromForm(form, event ? new Date(event.start_at) : undefined)
    if (typeof input === 'string') {
      setErr(input)
      return
    }
    if (date) setAsking({ action: 'edit', input })
    else await submit(input)
  }

  const submit = async (input: EventInput, scope: RepeatScope = 'all') => {
    setBusy(true)
    setErr('')
    try {
      if (input.remind_minutes >= 0) askNotificationPermission()
      if (event) await scheduleApi.update(event.id, input, { scope, date })
      else await scheduleApi.create(input)
      notify(event ? '日程已保存' : `已添加日程：${input.title}`)
      onSaved()
      onClose()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  const remove = () => {
    if (!event) return
    if (date) return setAsking({ action: 'delete' })
    confirm({
      title: `删除日程「${event.title}」？`,
      description: event.repeat !== 'none' ? `这是一个重复日程（${repeatText(event)}），所有重复都会一起删除。` : '删除后无法恢复。',
      confirmLabel: '删除',
      danger: true,
      onConfirm: () => doRemove('all'),
    })
  }

  const doRemove = async (scope: RepeatScope) => {
    if (!event) return
    try {
      await scheduleApi.remove(event.id, { scope, date })
      notify('日程已删除')
      onSaved()
      onClose()
    } catch (e: any) {
      notify('删除失败：' + e.message, true)
    }
  }

  const createNote = async () => {
    try {
      const title = form.title.trim() || '日程笔记'
      const n = await notesApi.create({ title, icon: '🗓️', content: `> ${form.startDate}${form.allDay ? '' : ' ' + form.startTime}${form.location ? ' · ' + form.location : ''}\n\n` })
      setNotes((list) => [n, ...(list || [])])
      set('noteId', n.id)
      notify(`已新建笔记「${title}」并关联，保存日程后生效`)
    } catch (e: any) {
      notify('新建笔记失败：' + e.message, true)
    }
  }

  useScheduleSettings() // the option labels show its time
  const remindOptions = form.allDay ? REMIND_ALLDAY : REMIND_TIMED
  const linked = notes?.find((n) => n.id === form.noteId)

  return (
    <Dialog
      title={event ? '编辑日程' : '新建日程'}
      description={event && event.repeat !== 'none' ? date ? `重复日程 · ${repeatText(event)}` : `重复日程 · ${repeatText(event)} · 修改会应用到所有重复` : undefined}
      onClose={onClose}
      wide
      mobileFullscreen
      footer={
        <>
          {event && (
            <button type="button" onClick={remove} className="ui-btn mr-auto">
              <Trash2 className="h-3.5 w-3.5" /> 删除
            </button>
          )}
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" onClick={save} disabled={busy} className="ui-btn ui-btn-primary">
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            保存
          </button>
        </>
      }
    >
      <form
        onSubmit={(e) => {
          e.preventDefault()
          void save()
        }}
        className="space-y-4"
      >
        <Field label="标题">
          <textarea
            autoFocus
            rows={2}
            value={form.title}
            onChange={(e) => set('title', e.target.value.replace(/\n/g, ' '))}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                e.preventDefault()
                void save()
              }
            }}
            className="ui-textarea min-h-[44px] resize-none py-2 text-[15px] font-medium leading-snug"
            placeholder="例如：周会"
          />
        </Field>
        <div className="flex items-center justify-between">
          <span className="text-[13px] text-ink">全天</span>
          <Switch
            checked={form.allDay}
            label="全天"
            onChange={(v) => {
              setForm((f) => ({ ...f, allDay: v, remind: v ? (f.remind > 0 && f.remind < 1440 ? NO_REMINDER : f.remind) : f.remind }))
            }}
          />
        </div>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Field label="开始">
            <div className="flex gap-2">
              <input
                type="date"
                value={form.startDate}
                min={event && isPastDay(new Date(event.start_at)) ? undefined : toDateInput(new Date())}
                onChange={(e) => {
                  const v = e.target.value
                  setForm((f) => withStart(f, v, f.startTime))
                }}
                className="ui-input min-w-0 flex-1"
              />
              {!form.allDay && <input type="time" value={form.startTime} onChange={(e) => { const v = e.target.value; setForm((f) => withStart(f, f.startDate, v)) }} className="ui-input w-[116px] shrink-0" />}
            </div>
          </Field>
          <Field label="结束">
            <div className="flex gap-2">
              <input type="date" value={form.endDate} min={form.startDate} onChange={(e) => set('endDate', e.target.value)} className="ui-input min-w-0 flex-1" />
              {!form.allDay && <input type="time" value={form.endTime} onChange={(e) => set('endTime', e.target.value)} className="ui-input w-[116px] shrink-0" />}
            </div>
          </Field>
        </div>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <RepeatSelect value={form} onChange={(p) => setForm((f) => ({ ...f, ...p }))} />
          <Field label="提醒" hint={form.remind >= 0 ? '到点在通知中心提醒，并发送浏览器通知' : undefined}>
            <select value={form.remind} onChange={(e) => set('remind', +e.target.value)} className="ui-select">
              {(remindOptions.includes(form.remind) ? remindOptions : [...remindOptions, form.remind].sort((a, b) => a - b)).map((m) => (
                <option key={m} value={m}>
                  {remindOption(m, form.allDay)}
                </option>
              ))}
            </select>
          </Field>
        </div>
        <RepeatDetails value={form} start={form.startDate} untilHint="留空表示一直重复" onChange={(p) => setForm((f) => ({ ...f, ...p }))} />
        <Field label="地点（可选）">
          <input value={form.location} onChange={(e) => set('location', e.target.value)} className="ui-input" placeholder="会议室、链接…" />
        </Field>
        <Field label="说明（可选）">
          <textarea value={form.description} onChange={(e) => set('description', e.target.value)} rows={4} className="ui-textarea min-h-[108px]" placeholder="补充议程、链接或背景说明…" />
        </Field>
        {projects && projects.length > 0 && (
          <Field label="所属项目（可选）" hint="评审会、发版窗口等；会显示在项目概览里">
            <select value={form.projectId} onChange={(e) => set('projectId', e.target.value)} className="ui-select">
              <option value="">不关联</option>
              {projects
                .filter((p) => !p.archived || p.id === form.projectId)
                .map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
            </select>
          </Field>
        )}
        <Field label="关联笔记（可选）" hint="例如会议纪要；在日程上可以一键打开">
          <div className="flex gap-2">
            <select value={form.noteId} onChange={(e) => set('noteId', e.target.value)} className="ui-select min-w-0 flex-1" disabled={!notes}>
              <option value="">{notes ? '不关联' : '加载中…'}</option>
              {notes?.map((n) => (
                <option key={n.id} value={n.id}>
                  {n.icon ? n.icon + ' ' : ''}
                  {noteTitle(n)}
                </option>
              ))}
            </select>
            {linked ? (
              <button
                type="button"
                className="ui-btn ui-btn-lg shrink-0"
                onClick={() => {
                  onClose()
                  openNote(linked.id)
                }}
              >
                <ExternalLink className="h-3.5 w-3.5" /> 打开
              </button>
            ) : (
              <button type="button" className="ui-btn ui-btn-lg shrink-0" onClick={createNote}>
                <FilePlus2 className="h-3.5 w-3.5" /> 新建笔记
              </button>
            )}
          </div>
        </Field>
        {err && (
          <div className="text-[12px] text-tone-error" role="alert">
            {err}
          </div>
        )}
        <button type="submit" hidden />
      </form>
      {asking && (
        <RepeatScopeDialog
          action={asking.action}
          scopes={asking.action === 'edit' && !singleOk ? ['following', 'all'] : undefined}
          onClose={() => setAsking(null)}
          onPick={(scope) => {
            setAsking(null)
            void (asking.action === 'edit' ? submit(asking.input, scope) : doRemove(scope))
          }}
        />
      )}
    </Dialog>
  )
}
