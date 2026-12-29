import { useEffect, useMemo, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { CalendarPlus, CheckCircle2, CornerDownLeft, Flag, FolderGit2, Hash, ListTodo, Loader2, Maximize2, Repeat2, Send, SlidersHorizontal, Trash2 } from 'lucide-react'
import { useShell } from './runtime'
import { FullscreenComposer } from '@workbench/ui'
import { planApi } from './bridges'
import {
  askNotificationPermission,
  NO_REMINDER,
  repeatText,
  reminderLabel,
  scheduleApi,
  TODO_PRIORITY_LABEL,
  todoApi,
  v2Api,
  type EventInput,
  type QuickParseResult,
  type TodoInput,
  type TodoList,
} from './api'
import { fmtDay, fmtTime, isPastDay, PAST_DAY_MSG, sameDay } from './dates'
import { hasTodoPrefix, parseQuick, parseQuickTodo, stripTodoPrefix, type QuickEvent, type QuickTodo } from './quickParse'

export type QuickMode = 'event' | 'todo'

/** Splits quick entry into the first line (natural-language title/time/tags) and optional remark lines. */
function splitQuickInput(raw: string): { head: string; note: string } {
  const trimmed = raw.trim()
  const nl = trimmed.indexOf('\n')
  if (nl < 0) return { head: trimmed, note: '' }
  return { head: trimmed.slice(0, nl).trim(), note: trimmed.slice(nl + 1).trim() }
}

/** Inserts a helper token onto the first line (before any remark lines). */
function appendTokenToFirstLine(raw: string, token: string): string {
  const nl = raw.indexOf('\n')
  const first = nl < 0 ? raw : raw.slice(0, nl)
  const rest = nl < 0 ? '' : raw.slice(nl)
  const sep = first.length > 0 && !/\s$/.test(first) ? ' ' : ''
  return `${first}${sep}${token} ${rest}`
}

export function quickToInput(q: QuickEvent, description = ''): EventInput {
  return {
    title: q.title,
    description,
    start_at: q.start.toISOString(),
    end_at: q.end.toISOString(),
    all_day: q.allDay,
    location: '',
    remind_minutes: q.remind,
    repeat: q.repeat,
    repeat_interval: q.repeatInterval,
    repeat_days: q.repeatDays,
    repeat_until: null,
    note_id: '',
    project_id: '',
  }
}

export function quickToTodoInput(q: QuickTodo, defaults?: { listId?: string; projectId?: string; description?: string }): TodoInput {
  return {
    list_id: q.listId || defaults?.listId || '',
    title: q.title,
    description: defaults?.description || '',
    priority: q.priority,
    tags: q.tags,
    due_at: q.due ? q.due.toISOString() : null,
    all_day: q.allDay,
    remind_minutes: q.due ? q.remind : NO_REMINDER,
    repeat: q.repeat,
    repeat_interval: q.repeatInterval,
    repeat_days: q.repeatDays,
    repeat_until: null,
    note_id: '',
    project_id: defaults?.projectId || '',
  }
}

// Labels live in @workbench/ui/datetime (shared with notes and projects); re-exported for this module's callers.
export { todoDueLabel, whenLabel } from '@workbench/ui/datetime'
import { todoDueLabel, whenLabel } from '@workbench/ui/datetime'

const PRIO_COLOR = ['', 'text-tone-info', 'text-tone-warn', 'text-tone-error']
const EVENT_CHIPS = ['今天', '明天', '后天', '09:00', '14:00', '15:00', '1小时', '全天', '每周']
const TODO_CHIPS = ['今天', '明天', '下周一', '!高', '!中', '!低']

/**
 * Natural-language entry for both calendar events and GTD todos.
 * Supports switching [日程 | 待办], auto-detects `todo ` / `待办 ` prefixes,
 * multi-line editing (extra lines become remarks), and fullscreen input on mobile or on demand.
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
  const { notify, mobileLayout } = useShell()
  const [mode, setMode] = useState<QuickMode>(defaultMode)
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [fullscreen, setFullscreen] = useState(false)
  const [projectId, setProjectId] = useState(defaultProjectId)
  const [asProjectTask, setAsProjectTask] = useState(false)
  const [serverParsed, setServerParsed] = useState<QuickParseResult | null>(null)
  const [ambiguousAsTag, setAmbiguousAsTag] = useState(false)
  const inlineRef = useRef<HTMLTextAreaElement | null>(null)
  const fullRef = useRef<HTMLTextAreaElement | null>(null)

  const minHeight = compact ? 48 : 64
  const maxHeight = compact ? 140 : 180

  useEffect(() => {
    if (!text.trim()) setMode(defaultMode)
  }, [defaultMode])

  useEffect(() => {
    setProjectId(defaultProjectId)
    if (!defaultProjectId) setAsProjectTask(false)
  }, [defaultProjectId])

  useEffect(() => {
    const el = inlineRef.current
    if (!el) return
    el.style.height = '0px'
    el.style.height = Math.min(Math.max(el.scrollHeight, minHeight), maxHeight) + 'px'
  }, [text, minHeight, maxHeight, mobileLayout])

  const { head, note } = useMemo(() => splitQuickInput(text), [text])
  const effectiveMode: QuickMode = hasTodoPrefix(head) ? 'todo' : mode

  const parsedEvent = useMemo(() => (effectiveMode === 'event' && head ? parseQuick(head) : null), [effectiveMode, head])
  const parsedTodo = useMemo(() => (effectiveMode === 'todo' && head ? parseQuickTodo(head, lists) : null), [effectiveMode, head, lists])
  const pastEvent = !!parsedEvent && isPastDay(parsedEvent.start)
  const canSubmit = effectiveMode === 'event' ? !!parsedEvent && !pastEvent : !!parsedTodo

  // A12：待办模式下防抖同步后端统一解析，支持「预计N分钟/小时」「周五前」「计划日期」「同名清单/标签歧义」。
  useEffect(() => {
    if (effectiveMode !== 'todo' || !head) {
      setServerParsed(null)
      setAmbiguousAsTag(false)
      return
    }
    setAmbiguousAsTag(false)
    let cancelled = false
    const timer = window.setTimeout(async () => {
      try {
        const now = new Date()
        const refDate = [now.getFullYear(), now.getMonth() + 1, now.getDate()].map((n) => String(n).padStart(2, '0')).join('-')
        const tz = Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai'
        const res = await v2Api.quickParse({
          text: stripTodoPrefix(head).trim() || head,
          reference_date: refDate,
          timezone: tz,
          current_list_id: defaultListId || undefined,
        })
        if (!cancelled) setServerParsed(res)
      } catch {
        if (!cancelled) setServerParsed(null)
      }
    }, 220)
    return () => {
      cancelled = true
      window.clearTimeout(timer)
    }
  }, [effectiveMode, head, defaultListId])

  const activeProjects = useMemo(() => projects.filter((p) => !p.archived || p.id === projectId), [projects, projectId])

  const openFullscreen = () => {
    flushSync(() => setFullscreen(true))
    const el = fullRef.current
    if (el) {
      el.focus()
      const end = el.value.length
      el.setSelectionRange(end, end)
    }
  }

  const switchMode = (next: QuickMode) => {
    if (next === 'event' && hasTodoPrefix(text)) setText(stripTodoPrefix(text))
    setMode(next)
  }

  const handleTextChange = (v: string) => {
    setText(v)
    if (hasTodoPrefix(splitQuickInput(v).head) && mode !== 'todo') setMode('todo')
  }

  const insertChip = (token: string) => {
    const next = appendTokenToFirstLine(text, token)
    setText(next)
    const el = fullRef.current
    if (el) {
      el.focus()
      requestAnimationFrame(() => {
        const nl = next.indexOf('\n')
        const pos = nl < 0 ? next.length : nl
        el.setSelectionRange(pos, pos)
      })
    }
  }

  const submit = async () => {
    if (busy) return
    if (effectiveMode === 'event') {
      if (!parsedEvent) return
      if (pastEvent) return notify(PAST_DAY_MSG, true)
      setBusy(true)
      try {
        if (parsedEvent.remind >= 0) askNotificationPermission()
        await scheduleApi.create(quickToInput(parsedEvent, note))
        notify(`已添加日程：${parsedEvent.title}（${whenLabel(parsedEvent.start, parsedEvent.end, parsedEvent.allDay)}）`)
        setText('')
        setFullscreen(false)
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
          description: note,
          status: 'todo',
          priority: parsedTodo.priority,
          milestone_id: '',
          due_at: parsedTodo.due ? parsedTodo.due.toISOString() : null,
          all_day: parsedTodo.allDay,
          remind_minutes: parsedTodo.due ? parsedTodo.remind : NO_REMINDER,
        })
        notify(`已添加项目任务 #${t.number}：${t.title}`)
      } else {
        const input = quickToTodoInput(parsedTodo, { listId: defaultListId, projectId, description: note })
        // A12：合入后端统一解析出的计划日期、预计耗时、截止/清单与标签消歧结果。
        if (serverParsed) {
          if (serverParsed.title) input.title = serverParsed.title
          if (serverParsed.planned_date && !serverParsed.due_at) {
            input.planned_date = serverParsed.planned_date
            input.due_at = null
          } else if (serverParsed.due_at) {
            input.due_at = serverParsed.due_at
            input.all_day = serverParsed.all_day ?? input.all_day
          }
          if ((serverParsed.est_minutes || 0) > 0) input.est_minutes = serverParsed.est_minutes
          if ((serverParsed.priority || 0) > 0) input.priority = serverParsed.priority || 0
          if (ambiguousAsTag && serverParsed.ambiguous_tag) {
            input.list_id = defaultListId || ''
            input.tags = Array.from(new Set([...(serverParsed.tags || []), serverParsed.ambiguous_tag]))
          } else {
            if (serverParsed.list_id) input.list_id = serverParsed.list_id
            if (serverParsed.tags && serverParsed.tags.length > 0) input.tags = serverParsed.tags
          }
        }
        await todoApi.create(input)
        // A12 修复：自建清单内录入无日期待办时，反馈目的地指向当前清单，不再错误提示收集箱。
        const destName = input.list_id ? lists?.find((l) => l.id === input.list_id)?.name || '当前清单' : '收集箱'
        const dateNote = input.due_at
          ? `截止 ${todoDueLabel(new Date(input.due_at), !!input.all_day)}`
          : input.planned_date
            ? `计划 ${input.planned_date}`
            : destName
        notify(`已添加待办：${input.title}（${dateNote}）`)
      }
      setText('')
      setFullscreen(false)
      onCreated?.()
    } catch (e: any) {
      notify('添加待办失败：' + e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const openFullForm = () => {
    setFullscreen(false)
    if (effectiveMode === 'todo' && onDetailTodo) {
      const input: TodoInput = parsedTodo
        ? quickToTodoInput(parsedTodo, { listId: defaultListId, projectId, description: note })
        : {
            list_id: defaultListId,
            title: stripTodoPrefix(head).trim(),
            description: note,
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
      const base = parsedEvent ? quickToInput(parsedEvent, note) : undefined
      onDetail(
        base ||
          quickToInput(
            { title: head, start: nextHalfHour(), end: new Date(nextHalfHour().getTime() + 3600000), allDay: false, repeat: 'none', remind: 10, matched: [] },
            note,
          ),
      )
      setText('')
    }
  }

  const modeTabs = (
    <div className="inline-flex shrink-0 items-center rounded-md border border-hairline bg-surface p-0.5 text-[12px]" role="tablist" aria-label="快速录入类型">
      <button
        type="button"
        role="tab"
        aria-selected={effectiveMode === 'event'}
        onClick={() => switchMode('event')}
        className={`inline-flex items-center gap-1 rounded-[5px] px-2.5 py-1 font-medium transition-colors ${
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
        onClick={() => switchMode('todo')}
        className={`inline-flex items-center gap-1 rounded-[5px] px-2.5 py-1 font-medium transition-colors ${
          effectiveMode === 'todo' ? 'bg-canvas text-ink shadow-xs' : 'text-muted hover:text-ink'
        }`}
      >
        <ListTodo className="h-3.5 w-3.5" />
        待办
      </button>
    </div>
  )

  const previewContent =
    effectiveMode === 'event' ? (
      parsedEvent ? (
        <>
          <span className="font-medium text-ink">{parsedEvent.title}</span>
          <span className={pastEvent ? 'text-tone-error' : ''}>{whenLabel(parsedEvent.start, parsedEvent.end, parsedEvent.allDay)}</span>
          {pastEvent && <span className="text-tone-error">· 不能添加过去的日期</span>}
          {parsedEvent.repeat !== 'none' && (
            <span className="inline-flex items-center gap-1">
              <Repeat2 className="h-3 w-3" />
              {repeatText({ repeat: parsedEvent.repeat, repeat_interval: parsedEvent.repeatInterval, repeat_days: parsedEvent.repeatDays })}
            </span>
          )}
          <span className="text-muted-soft">{reminderLabel(parsedEvent.remind, parsedEvent.allDay)}</span>
          {note && <span className="rounded-sm bg-surface-strong px-1.5 text-[11px] text-muted">含备注</span>}
        </>
      ) : head ? (
        <span className="text-tone-warn">还缺标题，例如「明天 15:00 周会」</span>
      ) : (
        <span className="text-muted-soft">支持「今天/明天/周五/12月3日」「下午3点半」「1小时」「每周一」，或输入「待办 」快记待办</span>
      )
    ) : parsedTodo ? (
      <>
        <span className="inline-flex items-center gap-1 font-medium text-ink">
          <CheckCircle2 className="h-3.5 w-3.5 text-[var(--cal-todo-solid)]" />
          {serverParsed?.title || parsedTodo.title}
        </span>
        <span>
          {serverParsed?.due_at
            ? `截止 ${todoDueLabel(new Date(serverParsed.due_at), !!serverParsed.all_day)}`
            : serverParsed?.planned_date
              ? `计划 ${serverParsed.planned_date}`
              : parsedTodo.due
                ? todoDueLabel(parsedTodo.due, parsedTodo.allDay)
                : defaultListId
                  ? `${lists?.find((l) => l.id === defaultListId)?.name || '当前清单'} · 无日期`
                  : '收集箱 · 无日期'}
        </span>
        {(serverParsed?.est_minutes || 0) > 0 && (
          <span className="rounded-sm bg-surface-strong px-1.5 text-[11px] text-ink">
            预计 {serverParsed?.est_minutes} 分钟
          </span>
        )}
        {serverParsed?.ambiguous_tag && (
          <button
            type="button"
            onClick={() => setAmbiguousAsTag((v) => !v)}
            className="rounded-sm bg-primary-soft px-1.5 text-[11px] text-primary-ink hover:underline"
            title="点击切换为清单归属或普通标签"
          >
            {ambiguousAsTag ? `已改为标签 #${serverParsed.ambiguous_tag}（点此改回清单）` : `清单:${serverParsed.ambiguous_tag}（点此改为标签）`}
          </button>
        )}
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
            {repeatText({ repeat: parsedTodo.repeat, repeat_interval: parsedTodo.repeatInterval, repeat_days: parsedTodo.repeatDays })}
          </span>
        )}
        {parsedTodo.due && <span className="text-muted-soft">{reminderLabel(parsedTodo.remind, parsedTodo.allDay)}</span>}
        {projectId && (
          <span className="inline-flex items-center gap-1 rounded-sm bg-primary-soft px-1.5 text-[11px] font-medium text-primary-ink">
            <FolderGit2 className="h-3 w-3" />
            {asProjectTask ? '落入项目看板任务' : '个人待办（关联项目）'}
          </span>
        )}
        {note && <span className="rounded-sm bg-surface-strong px-1.5 text-[11px] text-muted">含备注</span>}
      </>
    ) : head ? (
      <span className="text-tone-warn">还缺待办标题</span>
    ) : (
      <span className="text-muted-soft">无日期自动落入收集箱 · 支持「!高/!中/!低」「#清单/标签」「明天 15:00」「每周一」</span>
    )

  const projectControls =
    effectiveMode === 'todo' && activeProjects.length > 0 ? (
      <div className="flex flex-wrap items-center gap-1.5">
        <select
          value={projectId}
          onChange={(e) => {
            setProjectId(e.target.value)
            if (!e.target.value) setAsProjectTask(false)
          }}
          aria-label="关联项目"
          className="ui-select h-9 w-auto max-w-[160px] text-[13px] sm:h-8 sm:text-[12px]"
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
    ) : null

  const quickPlaceholder =
    placeholder ||
    (effectiveMode === 'todo'
      ? '快速添加待办：买咖啡 / 周五 交周报 !高 #工作 / 每天 背单词'
      : '快速添加日程：明天 15:00 周会 / 输入「待办 」直达待办')

  const chips = useMemo(() => {
    if (effectiveMode === 'event') return EVENT_CHIPS
    const listChips = lists.slice(0, 3).map((l) => `#${l.name}`)
    return [...TODO_CHIPS, ...listChips]
  }, [effectiveMode, lists])

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          {modeTabs}
          {!compact && !mobileLayout && projectControls}
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <button
            type="button"
            className="ui-btn ui-btn-ghost ui-btn-sm px-2 text-muted hover:text-ink"
            aria-label={effectiveMode === 'todo' ? '全屏输入待办' : '全屏输入日程'}
            title="全屏输入"
            onClick={openFullscreen}
          >
            <Maximize2 className="h-3.5 w-3.5" />
            {!compact && <span className="hidden sm:inline">全屏</span>}
          </button>
          {(onDetail || onDetailTodo) && (
            <button
              type="button"
              className="ui-btn ui-btn-ghost ui-btn-sm px-2 text-muted hover:text-ink"
              aria-label={effectiveMode === 'todo' ? '填写完整待办' : '填写完整日程'}
              title={effectiveMode === 'todo' ? '填写完整待办' : '填写完整日程'}
              onClick={openFullForm}
            >
              <SlidersHorizontal className="h-3.5 w-3.5" />
              {!compact && <span>完整表单</span>}
            </button>
          )}
        </div>
      </div>

      <div className="overflow-hidden rounded-lg border border-hairline bg-canvas shadow-xs transition-[border-color,box-shadow] duration-[var(--duration-fast)] focus-within:border-primary focus-within:shadow-[var(--focus-ring)] hover:border-hairline-strong">
        {mobileLayout ? (
          <div
            role="button"
            tabIndex={0}
            aria-label={effectiveMode === 'todo' ? '快速添加待办，点击全屏输入' : '快速添加日程，点击全屏输入'}
            onClick={openFullscreen}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault()
                openFullscreen()
              }
            }}
            style={{ minHeight }}
            className="cursor-text px-3.5 py-2.5 text-left"
          >
            <div className={`whitespace-pre-wrap break-words text-[15px] leading-relaxed ${text.trim() ? 'line-clamp-3 text-ink' : 'text-muted-soft'}`}>
              {text.trim() ? text : quickPlaceholder}
            </div>
          </div>
        ) : (
          <textarea
            ref={inlineRef}
            rows={2}
            value={text}
            autoFocus={autoFocus}
            onChange={(e) => handleTextChange(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                e.preventDefault()
                void submit()
              }
            }}
            placeholder={quickPlaceholder}
            aria-label={effectiveMode === 'todo' ? '快速添加待办' : '快速添加日程'}
            style={{ minHeight }}
            className="block w-full resize-none bg-transparent px-3.5 py-2.5 text-sm leading-relaxed text-ink outline-none placeholder:text-muted-soft"
          />
        )}

        <div className="flex items-center justify-between gap-2 border-t border-hairline-soft bg-surface/50 px-2.5 py-1.5">
          <span className="truncate text-[11.5px] text-muted-soft">
            {mobileLayout ? '点击输入区进入全屏编辑' : 'Enter 添加 · Shift+Enter 换行写备注'}
          </span>
          <button
            type="button"
            disabled={busy || !canSubmit}
            onClick={() => void submit()}
            aria-label={effectiveMode === 'todo' ? '添加待办' : '添加日程'}
            className="ui-btn ui-btn-primary ui-btn-sm shrink-0"
          >
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <CornerDownLeft className="h-3.5 w-3.5" />}
            {effectiveMode === 'todo' ? '添加待办' : '添加日程'}
          </button>
        </div>
      </div>

      <div className="flex min-h-[18px] flex-wrap items-center gap-x-2 gap-y-1 text-[12px] text-muted" aria-live="polite">
        {previewContent}
      </div>

      <FullscreenComposer
        open={fullscreen}
        onClose={() => setFullscreen(false)}
        ariaLabel={effectiveMode === 'todo' ? '快速新建待办全屏输入' : '快速新建日程全屏输入'}
        title={modeTabs}
        headerRight={
          <button
            type="button"
            disabled={busy || !canSubmit}
            onClick={() => void submit()}
            className="ui-btn ui-btn-primary h-9 px-3.5 text-[13px]"
          >
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
            添加
          </button>
        }
        footer={
          <div className="space-y-2.5">
            <div className="flex items-center gap-1.5 overflow-x-auto pb-0.5 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
              {chips.map((chip) => (
                <button
                  key={chip}
                  type="button"
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() => insertChip(chip)}
                  className="shrink-0 rounded-full border border-hairline bg-canvas px-2.5 py-1 text-[12.5px] font-medium text-body hover:border-primary/50 hover:text-primary active:scale-95"
                >
                  {chip}
                </button>
              ))}
            </div>
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5">
                {(onDetail || onDetailTodo) && (
                  <button
                    type="button"
                    onClick={openFullForm}
                    className="ui-btn ui-btn-ghost h-9 px-2.5 text-[13px]"
                  >
                    <SlidersHorizontal className="h-4 w-4" />
                    完整表单
                  </button>
                )}
                {text.trim() && (
                  <button
                    type="button"
                    onClick={() => {
                      setText('')
                      fullRef.current?.focus()
                    }}
                    className="ui-btn ui-btn-ghost h-9 px-2.5 text-[13px] text-muted hover:text-tone-error"
                    aria-label="清空输入"
                  >
                    <Trash2 className="h-4 w-4" />
                    清空
                  </button>
                )}
              </div>
              <div className="flex items-center gap-2.5">
                <span className="hidden text-[12px] text-muted-soft sm:inline">⌘/Ctrl + Enter 添加</span>
                <button
                  type="button"
                  disabled={busy || !canSubmit}
                  onClick={() => void submit()}
                  className="ui-btn ui-btn-primary h-9 px-4 text-[13px]"
                >
                  {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Send className="h-3.5 w-3.5" />}
                  {effectiveMode === 'todo' ? '添加待办' : '添加日程'}
                </button>
              </div>
            </div>
          </div>
        }
      >
        <div className="flex min-h-0 flex-1 flex-col gap-3">
          <textarea
            ref={fullRef}
            value={text}
            onChange={(e) => handleTextChange(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && (e.metaKey || e.ctrlKey) && !e.nativeEvent.isComposing) {
                e.preventDefault()
                void submit()
              }
            }}
            placeholder={
              effectiveMode === 'todo'
                ? '例如：周五 交周报 !高 #工作\n换行可补充备注说明…'
                : '例如：明天 15:00 周会 1小时 每周一\n换行可补充议程或备注…'
            }
            aria-label={effectiveMode === 'todo' ? '待办输入内容' : '日程输入内容'}
            className="min-h-[140px] w-full flex-1 resize-none bg-transparent text-[16px] leading-relaxed text-ink outline-none placeholder:text-muted-soft"
          />

          <div className="rounded-xl border border-hairline-soft bg-surface/75 px-3.5 py-2.5">
            <div className="mb-1 text-[11px] font-medium text-muted-soft">实时识别预览</div>
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px] text-muted" aria-live="polite">
              {previewContent}
            </div>
            {note && <div className="mt-1.5 line-clamp-2 whitespace-pre-wrap border-t border-hairline-soft pt-1.5 text-[12px] text-muted">{note}</div>}
          </div>

          {!compact && projectControls && (
            <div className="rounded-xl border border-hairline-soft bg-surface/50 px-3.5 py-2.5">
              <div className="mb-1.5 text-[11.5px] font-medium text-muted">关联项目</div>
              {projectControls}
            </div>
          )}
        </div>
      </FullscreenComposer>
    </div>
  )
}

export function nextHalfHour(from = new Date()): Date {
  const d = new Date(from)
  d.setSeconds(0, 0)
  d.setMinutes(d.getMinutes() < 30 ? 30 : 60)
  return d
}
