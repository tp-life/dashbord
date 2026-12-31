// 今日学习的计划、恢复和专注入口。建议、编辑草案与已采纳基线分离，实时刷新不能覆盖用户尚未提交的选择。
import { createPortal } from 'react-dom'
import { useEffect, useRef, useState } from 'react'
import { ArrowDown, ArrowUp, BookOpen, Code2, Lock, Play, Target, Trash2, Unlock } from 'lucide-react'
import { api, Card, Dialog, Notice, Tag } from './runtime'
import { errText, newID } from './shared'
import { useStudyProgress } from './studyProgress'
import type { StudyWorkspace } from './studyWorkspace'
import { pendingSession, StudyFallback, StudyReceipts } from './StudyFallback'
import type { ReviewAccess, TodayDisplay } from './api'
import { RecordInfo, recordLink, useRecords } from './GoalRecords'
import { StudyCalendar } from './StudyCalendar'
import { PlanComparison, PlanDiff, needsProgressReview } from './PlanComparison'
import { Extension } from './StudyExtensions'
import { DispatchEditor, modeNames } from './DispatchEditor'
import { ReviewDownloads } from './ReviewDownloads'
import { OfflineSetup } from './OfflineSetup'
import { StudyDownloads } from './StudyDownloads'
import { useFocusLibrary } from './FocusReading'
import { FocusInk } from './FocusInk'
import { SessionReceipt, StudyHandoff } from './StudyHandoff'
import { StudyFocus } from './StudyFocus'
import { clockText, focusNames as modes, saveStudy, type Change, type Day, type Focus, type Plan, type Session, type StudyData, type Task } from './study'

// 只有后端确认来源状态后才展示具体原因。缺失字段不能推断会员权限或当日无任务。
const emptyHints = {
  review_pending: '休假记录尚未完整，暂缓自动派题。请在复习中心核对。',
  paused: '休假期间不自动派题。你仍可自行安排学习。',
  no_catalog: '本机尚无题库目录。可以先自由练习，或到题库同步目录。',
  paid_only: '当前目录只有会员题，未自动加入。可在题库选取其他题目。',
  unavailable: '暂时无法读取题库，请稍后重试。',
  empty: '当前没有待安排的任务。可添加自由学习或选择其他目标。',
}
const budgets = [5, 15, 30, 45, 60, 90, 120, 0]
/** 草案绑定原规划日及操作号，处理跨日刷新和同一次提交重发。 */
type Draft = { id: string; day: Day; plan: Plan }
/** pageBudget 接收日投影与拟采纳任务，返回预计分钟。并发会话的精确区间并集由服务端最终复核。 */
function pageBudget(data: StudyData, items: Task[]): number {
  const a = data.agenda
  return items.reduce((sum, t) => {
    if (a.done[t.id]) return sum
    const used = a.task_seconds[t.id] ?? 0
    return sum + Math.max(0, t.minutes - Math.floor(used / 60))
  }, Math.ceil(a.seconds / 60))
}

/** StudyDayView 接收学习工作区、网络与身份反馈函数、一次性专注入口、刷新序号、展示密度、题目和卡片导航回调，返回日计划或专注页。读取失败时保留上次内容及待确认草案。 */
export function StudyDayView({ workspace, availability, quickFocus, rev, density, onOpen, onReview }: TodayDisplay & {
  workspace: StudyWorkspace; availability: (state: 'online' | 'offline' | 'locked') => void; quickFocus?: boolean
  rev: number; onOpen: (slug: string, mode: 'daily' | 'review' | 'retest') => void; onReview: () => void
}) {
  const deviceZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  const [zone, setZone] = useState('')
  const [zoneInput, setZoneInput] = useState('')
  const [budget, setBudget] = useState<number>()
  // 短练是一次性意图。收到匹配预算的有效响应后消费，避免因清除标记再请求一次规划日。
  const quick = useRef(false)
  const [reload, refresh] = useState(0)
  const [data, setData] = useState<StudyData>()
  const sources = useRecords(Object.values(data?.records ?? {}).map(record => ({ record })), rev)
  const [draft, setDraft] = useState<Draft>()
  const [error, setError] = useState('')
  const [loadError, setLoadError] = useState('')
  const taskList = useRef<HTMLOListElement>(null)
  const freeTitle = useRef<HTMLInputElement>(null)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [expanded, setExpanded] = useState(false)
  const [booking, setBooking] = useState('')
  const [summary, setSummary] = useState<{ id: string; title: string; done: boolean }>()
  // 番茄钟快捷入口仅影响下一次明确选择。关闭、刷新与普通开始不改变目标偏好，也不修改现有会话的限时。
  const [chooseFocus, setChooseFocus] = useState(false)
  const [prepared, setPrepared] = useState('')
  const [mode, setMode] = useState<Focus['mode'] | ''>('')
  const [work, setWork] = useState<number>()
  const [rest, setRest] = useState(5)
  const [title, setTitle] = useState('')
  const [minutes, setMinutes] = useState(15)
  const [running, setRunning] = useState<{ session: Session; offset: number; immersed?: boolean }>()
  const [offset, setOffset] = useState(0)
  const [retry, setRetry] = useState<Change>()
  // 注销后禁止异步响应恢复旧工作区的界面，重新进入今日页才重新取授权。
  const locked = useRef(false)
  // 专注中不切换计划或重建计时器。确认后仍需更新可恢复副本，避免刚写完笔记又断网时退回旧内容。
  const receipt = useRef(0)
  const progress = useStudyProgress(workspace, () => {
    receipt.current++
    refresh(n => n + 1)
  }, () => {
    locked.current = true
    availability('locked')
    setRunning(undefined); setData(undefined); setDraft(undefined); setSummary(undefined); setRetry(undefined)
    setError(''); setTitle(''); setBooking(''); setPrepared(''); setLoading(false)
    setLoadError('工作区已锁定，请重新进入今日学习。')
  })
  const { connect, restore, cache, clear } = progress
  // 只有用户点开阅读区后才解锁阅读副本。退出专注仍允许确认已排队的行号，身份撤销立即终止队列。
  const [readDuringFocus, enableReading] = useState(false)
  useEffect(() => {
    if (!progress.protectedCopy) enableReading(false)
  }, [progress.protectedCopy])
  const reading = useFocusLibrary(readDuringFocus && progress.protectedCopy ? workspace.current : undefined, progress.offline, rev, clear)
  const viewRev = running ? 0 : rev
  useEffect(() => {
    if (!locked.current) availability(progress.offline ? 'offline' : 'online')
  }, [progress.offline, availability])
  useEffect(() => {
    if (quickFocus && !running) setChooseFocus(true)
  }, [quickFocus, running])
  useEffect(() => {
    if (locked.current) return
    if (running && !receipt.current) return
    receipt.current = 0
    if (!navigator.onLine) { void restore(); setLoading(false); return }
    let stale = false
    let midnight: number | undefined
    const query = new URLSearchParams({ device_zone: deviceZone, protect: '1' })
    if (zone && !running) query.set('zone', zone)
    if (budget !== undefined && !running) query.set('budget', String(budget))
    setLoading(true)
    // 变更预算或切换时区后，较慢的旧响应不能把用户带回旧预览。跨午夜只刷新建议，保留待核对草案。
    api<StudyData & { access?: ReviewAccess }>('/api/practice/study-day?' + query, { timeoutMs: 12000 }).then(async ({ access, ...result }) => {
      if (stale || locked.current || !await connect(access) || stale || locked.current) return
      if (running) {
        void cache(result, result.now * 1000 - Date.now())
        return
      }
      setLoadError('')
      setData(result)
      // 只有主动选择短练且没有合适任务时才创建本地草案。后台刷新和普通预算切换不补写任务。
      if (quick.current && budget === 5) {
        const proposal = result.proposal.plan
        if (!proposal.items.length && !result.agenda.merged) {
          setDraft({ id: newID(), day: result.agenda.day, plan: { ...proposal, reason: '五分钟自由练习',
            items: [{ id: '', kind: 'manual', ref: newID(), title: '自由练习 · 写下一个问题并尝试回答', reason: '短时自测', minutes: 5, locked: false }] } })
        }
        quick.current = false
        revealTasks()
      }
      const correction = result.now * 1000 - Date.now()
      setOffset(correction)
      // 时区预览不是已采纳的规划日，不能替换原工作区的离线副本。
      if (!zone) void cache(result, correction)
      midnight = window.setTimeout(() => refresh(n => n + 1), Math.max(1000, (result.end - result.now) * 1000))
    }).catch(async e => {
      if (stale || locked.current) return
      if (e.status === 401 || e.status === 403) { clear(); return }
      quick.current = false
      if ((!e.status || e.status >= 500) && await restore()) return
      if (!stale && !locked.current) setLoadError(errText(e, '无法读取学习日'))
    })
      .finally(() => { if (!stale) setLoading(false) })
    return () => { stale = true; window.clearTimeout(midnight) }
  }, [viewRev, reload, budget, zone, deviceZone, running, connect, cache, restore, clear])

  /** submit 接收确认事件 change、可选的最新学习日快照 snapshot 及本次沉浸状态 immersed，返回异步完成信号。开始成功后使用原操作号进入会话，失败不清空编辑内容。 */
  async function submit(change: Change, snapshot = data, immersed?: boolean) {
    setBusy(true)
    setError('')
    try {
      const saved = await saveStudy(change, progress.scope)
      if (locked.current) return
      setRetry(undefined)
      setSummary(undefined)
      if ('focus' in saved) {
        const session = { ...saved.focus, id: saved.id, day: saved.day, seconds: 0, break: 0, done: false, note: '' }
        // 重发开始操作时，回执携带的仍是原始开始时间。沿用最近一次校时差，不能从重发时刻重新倒计时。
        const correction = retry?.id === saved.id ? offset : saved.focus.started * 1000 - Date.now()
        if (snapshot) await cache(snapshot, correction, session)
        if (!locked.current) setRunning({ session, offset: correction, immersed })
      } else {
        setDraft(undefined)
        setBudget(undefined)
        setZone('')
        setLoading(true)
        refresh(n => n + 1)
      }
    } catch (e) {
      if (locked.current) return
      const status = (e as { status?: number }).status
      if (status === 401 || status === 403) { clear(); return }
      setError(errText(e, '保存失败，草案已保留'))
      // 切换时旧停点已经确认。新会话若未收到回执，回到今日页复用原操作号，避免再次分配计时会话。
      if (running) setRunning(undefined)
      // 计划冲突不能用相同的过期基线盲目重试。保留用户的完整编辑并刷新，随后由用户主动核对差异。
      if (status === 409 && 'plan' in change) {
        setDraft({ id: change.id, day: change.day, plan: change.plan })
        setRetry(undefined)
        refresh(n => n + 1)
      } else setRetry(change)
    } finally { setBusy(false) }
  }

  /** source 接收任务 t，返回已有题卡入口，手填内容及未解析定位只展示原文，避免直接执行存储中的任意链接。 */
  function source(t: Task) {
    const href = recordLink(data?.records?.[t.id], sources)
    if (href) return () => { window.location.hash = href }
    if (t.kind === 'cards') return onReview
    if (t.kind === 'review' || t.kind === 'problem') return () => onOpen(t.ref, t.kind === 'review' ? 'retest' : 'daily')
  }

  /** switchFocus 接收用户确认的目标任务 task、沉浸状态 immersed 和取消信号 signal，异步核对工作区和规划日，返回完成信号。版本变化或网络错误时留在原停点。
   * 先读取最新会话再决定接续或开始，不能用切换前的本地任务列表推断其他设备是否刚刚完成该任务。
   */
  async function switchFocus(task: Task, immersed: boolean, signal: AbortSignal) {
    const scope = progress.scope
    if (!scope || !data || !navigator.onLine || locked.current) throw new Error('请联网核对当前工作区。')
    const query = new URLSearchParams({ device_zone:deviceZone })
    let fresh: StudyData
    try {
      fresh = await api<StudyData>('/api/practice/study-day?' + query, {
        headers: { 'X-Practice-Scope': scope }, cache: 'no-store', timeoutMs: 12000, signal,
      })
    } catch (e) {
      const status = (e as { status?: number }).status
      if (status === 401 || status === 403) clear()
      throw e
    }
    if (locked.current || signal.aborted) return
    const agenda = fresh.agenda
    const target = agenda.plan?.items.find(item => item.id === task.id)
    if (!target || agenda.merged || agenda.version !== data.agenda.version || agenda.done[task.id] ||
      agenda.day.date !== data.agenda.day.date || agenda.day.zone !== data.agenda.day.zone) {
      throw new Error('目标已完成或计划已变化。原停点已保存，请返回今日学习核对。')
    }
    const correction = fresh.now * 1000 - Date.now()
    setData(fresh)
    setOffset(correction)
    await begin(target, fresh, correction, immersed)
  }

  // 离线只读本机允许范围，防止恢复时越过用户选择的目标。跨日遗留会话不能借同名任务跳到今天的路线。
  const agenda = progress.offline ? progress.copy?.agenda : data?.agenda
  const route = running && agenda && !agenda.merged && running.session.day.date === agenda.day.date && running.session.day.zone === agenda.day.zone
    ? { items: 'items' in agenda ? agenda.items : agenda.plan?.items ?? [], done:agenda.done,
        move: !progress.offline && progress.scope && !zone && !draft && budget === undefined ? switchFocus : undefined }
    : undefined
  if (running) return <StudyFocus key={running.session.id} startImmersed={running.immersed} plan={route}
    goal={progress.offline ? undefined : data?.goals.find(goal => goal.id === running.session.task.goal)} noteAccess={{ scope:progress.scope, revoke:clear, open:id => { window.location.hash = '#notes/' + encodeURIComponent(id) } }} reading={progress.protectedCopy ? { ...reading, activate: () => enableReading(true) } : undefined} session={running.session} offset={running.offset} save={progress.save}
    waiting={progress.entries.filter(entry => entry.ticket.change.point.session === running.session.id).length} protectedCopy={progress.protectedCopy} offline={progress.offline} open={progress.offline ? undefined : source(running.session.task)} onExit={(done, queued) => {
    if (locked.current) return
    setSummary(queued ? undefined : { id: running.session.id, title: running.session.task.title, done })
    setLoading(true)
    setRunning(undefined)
  }} />
  if (locked.current) return <Notice tone="info">{loadError}</Notice>
  if (progress.offline) return <StudyFallback progress={progress} resume={(session, offset) => setRunning({ session, offset })} reload={() => refresh(n => n + 1)} />
  const warning = (error || loadError) && <Notice tone="error">{error || loadError}
    {loadError && data && ' · 上次更新 ' + new Date(data.now * 1000).toLocaleString()} {retry && <button className="underline" disabled={busy} onClick={() => void submit(retry)}>重试保存</button>}
    <button className="ml-2 underline" onClick={() => { setZone(''); setBudget(undefined); quick.current = false; setError(''); refresh(n => n + 1) }}>刷新</button></Notice>
  if (!data) return <><StudyReceipts progress={progress} />{warning || <div className="ui-skeleton h-40 rounded-xl" />}</>
  const a = data.agenda
  const preview = !a.plan || !!draft || budget !== undefined
  const plan = draft?.plan ?? (preview ? data.proposal.plan : a.plan!)
  // 会话起点和完成回执不会改变计划版本。同步后单独检查受保护项，避免覆盖刚从另一台设备开始的进度。
  const otherDay = !!draft && (draft.day.date !== a.day.date || draft.day.zone !== a.day.zone)
  const stale = !!draft && (otherDay || (draft.plan.parent || '') !== a.version || needsProgressReview(a, draft.plan))
  const comparisonKey = JSON.stringify([a.day, a.version, a.started, a.done, a.task_seconds, a.seconds, data.goals.map(g => g.version), draft?.id, progress.scope])
  const sessions = a.sessions.filter(s => !s.done && !a.done[s.task.id]).map(s => pendingSession(s, progress.entries))
  const savedSession = summary && !loading && !loadError ? a.sessions.find(s => s.id === summary.id) : undefined
  const available = a.plan?.items.filter(t => !a.done[t.id] && !a.started[t.id]) ?? []
  const readyFocus = available.find(t => t.kind === 'manual' && t.ref === prepared)
  const next = a.plan?.items.find(t => !a.done[t.id])
  const current = sessions[0]
  /** preferred 接收已采纳任务和可选的最新学习日快照，返回本次手选模式或该任务所属目标的默认值。旧记录和失效目标回退自由专注。 */
  function preferred(task?: Task, snapshot = data): Focus['mode'] {
    return mode || snapshot?.goals.find(g => g.id === task?.goal)?.focus_mode || 'free'
  }
  /** interval 接收可选任务和当前模式，返回工作分钟数。限时按任务长度，番茄钟不超过较短任务的预计时间。 */
  function interval(task: Task | undefined, value: Focus['mode']) {
    const duration = task?.minutes ?? 25
    if (value === 'free' || value === 'deep') return duration
    return work ?? (value === 'timed' ? duration : Math.min(25, duration))
  }
  const selectedMode = preferred(next)
  // 预览、合并与空计划需要完整核对，简洁模式只在已采纳且可直接执行时折叠。
  const compact = density === 'compact' && !preview && !a.merged && !!(current || next)
  const collapsed = compact && !expanded
  const upcoming = plan.items.find(t => !a.done[t.id] && t.id !== (current?.task.id ?? next?.id))
  const used = pageBudget(data, plan.items)
  const over = plan.budget > 0 ? Math.max(0, used - plan.budget) : 0
  const completed = a.plan?.items.filter(t => a.done[t.id]).length ?? 0
  const before = a.plan?.items ?? []
  const disabled = busy || loading || stale || !!loadError
  // 仅阻止继续已申请完成或仍需核对的原会话。其他会话和计划编辑不依赖这条停点的回执。
  const refused = new Set(progress.entries.filter(e => e.ticket.rejected).map(e => e.ticket.change.point.session))
  const blocked = current?.done || !!current && refused.has(current.id)
  const action = data.action
  const showSuggestion = !draft && budget === undefined && !zone
  // 新账号也会收到题库推荐。首访以服务端学习记录为准，只有未采纳的建议可收起，草稿、离线回执和错误仍然可见。
  const firstVisit = action.kind === 'start' && showSuggestion && !a.plan && !a.merged &&
    !progress.entries.length && !progress.broken && !retry && !warning
  const urgent = action.kind === 'review' && showSuggestion
  const shortBudget = Math.min(plan.budget || 15, 15)
  const canSwitch = !preview && plan.items.some(t => !a.done[t.id] && t.id !== (current?.task.id ?? next?.id))

  const activeTask = current?.task ?? next
  const activeGoal = activeTask?.goal ? data.goals.find(g => g.id === activeTask.goal) : undefined
  const emptySource = !draft && preview ? data.empty_source : undefined

  /** previewShort 无参数，按五分钟重新请求可核对的建议，无返回值。读取失败保留原日计划，手改中不覆盖用户草稿。 */
  function previewShort() {
    if (disabled || draft || a.merged) return
    quick.current = true
    setBudget(5)
    refresh(n => n + 1)
  }

  /** enterFree 无参数，打开自由任务输入框，不写库也不确认预算。切页后引用失效时静默退出。 */
  function enterFree() {
    if (disabled || a.merged) return
    if (!preview) adjust()
    setExpanded(true)
    requestAnimationFrame(() => {
      freeTitle.current?.focus({ preventScroll: true })
      freeTitle.current?.scrollIntoView({ block: 'center' })
    })
  }

  /** revealTasks 无参数，展开并定位可替换任务列表。等折叠区渲染后再聚焦，切页后引用为空时无需处理。 */
  function revealTasks() {
    setExpanded(true)
    requestAnimationFrame(() => {
      taskList.current?.focus({ preventScroll: true })
      taskList.current?.scrollIntoView({ block: 'center' })
    })
  }
  /** adjust 无参数，创建以已采纳版本为基线的草案。仅在有计划时可用，不自动确认设备合并。 */
  function adjust() {
    if (a.plan) edit({ ...a.plan, parent: a.version, allow_over: false, reason: a.merged ? '核对多设备合并结果' : '调整日计划' })
  }

  /** edit 接收待预览的完整计划，替换操作号，避免保存失败后把两种内容绑定到同一次提交。无返回值。 */
  function edit(value: Plan) {
    setRetry(undefined)
    setDraft({ id: newID(), day: a.day, plan: value })
  }

  /** applyComparison 接收核对后的候选版本，只带入本机编辑器，不写库。重新分配操作号并移除上次失败提示，无返回值。 */
  function applyComparison(value: Plan) {
    setError('')
    edit(value)
    revealTasks()
  }

  /** replace 接收新任务数组，返回空。调整后清除上次超时许可，用户须核对新的差额。 */
  function replace(items: Task[]) {
    edit({ ...plan, items, reason: '手动调整今天的任务', allow_over: false })
  }

  // 调整时统一使用已确认的锁定状态。解锁和移除分两次确认，避免本次拖动或重算越过仍然生效的锁。
  const savedLocks = new Set(before.filter(t => t.locked).map(t => t.id))
  /** movable 接收任务快照或越界的空值，返回是否可以手动换位或移出。无写入或错误。 */
  function movable(t?: Task) {
    return !!t && !t.locked && !a.started[t.id] && !savedLocks.has(t.id)
  }

  /** move 接收任务下标及方向，交换两项。边界或受保护任务返回空，不修改原数组。 */
  function move(i: number, by: number) {
    const items = [...plan.items]
    const other = items[i + by]
    if (!movable(items[i]) || !movable(other)) return
    items[i + by] = items[i]
    items[i] = other
    replace(items)
  }

  /** prepareFocus 无参数，把自由专注加入当前草案，无返回值。保留原任务与预算，超时仍需单独核对。 */
  function prepareFocus() {
    const ref = newID()
    setPrepared(ref)
    replace([...plan.items, { id: '', kind: 'manual', ref, title: '自由专注 · 25 分钟', reason: '番茄钟', minutes: 25, locked: false }])
    setChooseFocus(false)
    revealTasks()
  }

  /** startFocus 接收已采纳且尚未开始的任务，无返回值。采用服务端校时和任务复核，保存失败沿用原操作号重试。 */
  function startFocus(task: Task) {
    setChooseFocus(false)
    void submit({ id: newID(), day: a.day, focus: { task, mode: 'pomodoro', work: 25, rest: 5, started: 0 } })
  }

  /** begin 接收已采纳任务、可选的新学习日投影、校时差及本次沉浸状态，异步进入会话，无返回值。
   * 今日页与专注切换共用计时参数、拒绝处理和开始操作。校验失败在当前界面提示，避免离开后看不到原因。
   */
  async function begin(task: Task, snapshot = data, correction = offset, immersed?: boolean) {
    if (!snapshot) return
    const day = snapshot.agenda
    const original = day.sessions.find(item => item.task.id === task.id && !item.done && !day.done[task.id])
    const session = original && pendingSession(original, progress.entries)
    const actual = preferred(task, snapshot)
    const duration = interval(task, actual)
    let problem = ''
    if (session && progress.entries.some(entry => entry.ticket.rejected && entry.ticket.change.point.session === session.id)) {
      problem = '请先核对该会话的被拒停点。'
    } else if (session?.done) problem = '任务的完成操作还在等待确认。'
    else if (!session && (!Number.isInteger(duration) || duration < 1 || duration > 1440 ||
      actual === 'pomodoro' && (!Number.isInteger(rest) || rest < 1 || rest > 60))) {
      problem = '学习需填 1 至 1440 分钟，休息需填 1 至 60 分钟，请使用整数。'
    }
    if (problem) {
      if (running) throw new Error(problem)
      setError(problem)
      return
    }
    if (session) setRunning({ session, offset: correction, immersed })
    else await submit({ id: newID(), day: day.day, focus: { task, mode: actual, work: duration, rest: actual === 'pomodoro' ? rest : 5, started: 0 } }, snapshot, immersed)
  }

  const rules = plan.dispatch ?? { mode: 'assist' as const }
  const granted = rules.mode !== 'auto' || data.goals.some(g => {
    const q = rules.goals?.[g.id]
    return q?.auto && q.weight > 0
  })

  /** replan 无参数，按当前草案的授权生成临时建议。版本不一致时拒绝覆盖，保留原草案供比较。 */
  async function replan() {
    if (!granted) { setError('请先授权至少一个正权重目标'); return }
    setBusy(true)
    setError('')
    try {
      const query = new URLSearchParams({ zone: a.day.zone, budget: String(plan.budget) })
      const result = await api<StudyData>('/api/practice/study-day/preview?' + query, { method: 'POST', body: JSON.stringify(rules) })
      if (result.agenda.version !== a.version || result.agenda.day.date !== a.day.date) {
        refresh(n => n + 1)
        throw new Error('规划日期或版本已变化，请核对最新安排')
      }
      const proposed = result.proposal.plan
      // 临时锁定的任务和手填项也必须保留，预算超支时交给用户重新确认。
      const keep = plan.items.filter(t => !movable(t) || t.kind === 'manual')
      const existing = new Set(keep.map(t => t.id))
      setData(result)
      edit({ ...proposed, items: [...keep, ...proposed.items.filter(t => !existing.has(t.id))] })
    } catch (e) { setError(errText(e, '暂时无法计算建议')) }
    finally { setBusy(false) }
  }

  /** cancel 无参数，放弃当前预览并重新读取最后确认版本。网络异常交给加载区域展示。 */
  function cancel() {
    // 五分钟预览会主动定位任务列表，取消后恢复新手首屏，避免把自动展开误当成用户偏好。
    if (action.kind === 'start') setExpanded(false)
    quick.current = false
    setPrepared('')
    setDraft(undefined); setBudget(undefined); setZone(''); setRetry(undefined); setError(''); refresh(n => n + 1)
  }

  return <Card title={preview ? '安排今天' : '今日计划'} description={a.day.date + ' · ' + a.day.zone + ' · 已学习 ' + clockText(a.seconds) + ' · 休息 ' + clockText(a.break)}>
    <div className="space-y-4 text-sm">
      <StudyReceipts progress={progress} />
      {warning}
      <Dialog open={chooseFocus} title="25 分钟专注" description="选择一个未开始的任务。每轮学习 25 分钟，休息 5 分钟。已有停点沿用原计时方式。"
        onClose={() => setChooseFocus(false)} footer={<button className="ui-btn" onClick={() => setChooseFocus(false)}>取消</button>}>
        {a.merged ? <Notice>请先核对合并后的今日计划。</Notice> : <div className="space-y-3 text-sm">
          {preview ? <p>先确认今天的安排，再选择要专注的任务。</p> : available.length ?
            available.map(t => <div key={t.id} className="flex flex-wrap items-center justify-between gap-2">
              <span className="min-w-0 flex-1 break-words">{t.title} · 预计 {t.minutes} 分钟</span>
              <button className="ui-btn ui-btn-primary" disabled={disabled} onClick={() => startFocus(t)}>开始专注</button>
            </div>) : <p>今天没有尚未开始的任务。可回到今日页接续停点。</p>}
          <button className="ui-btn" disabled={disabled || plan.items.length >= 128 || plan.items.some(t => t.ref === prepared)}
            onClick={prepareFocus}>添加 25 分钟自由专注到草案</button>
        </div>}
      </Dialog>
      {!preview && !a.merged && readyFocus && <button className="ui-btn ui-btn-primary" disabled={disabled}
        onClick={() => startFocus(readyFocus)}>开始 25 分钟自由专注</button>}
      {/* 复用同一份预览和任务列表。手机按钮只调整待核对的预算，不改已确认的时区、锁定项或历史时长。 */}
      {!draft && !a.merged && !firstVisit && createPortal(<div className="fixed inset-x-0 z-10 flex justify-center gap-2 border-t border-hairline bg-surface py-1 pl-2 pr-16 sm:hidden"
        style={{ bottom: 'calc(var(--mobile-nav-h, env(safe-area-inset-bottom)) + var(--ticker-h, 0px) + 3rem)' }}>
        <button className="ui-btn min-h-11 flex-1" onClick={revealTasks}>今日任务 · {plan.items.length}</button>
        <button className="ui-btn min-h-11 flex-1" disabled={disabled} onClick={previewShort}>5 分钟练习</button>
      </div>, document.body)}
      {action.kind === 'start' && showSuggestion && <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl bg-surface-subtle p-4">
        <div className="min-w-0 space-y-1">
          <h3 className="font-semibold text-ink">今天想学什么？</h3>
          <p className="text-muted">先试 5 分钟，写下一个问题并尝试回答。想每天接着学，再创建目标。</p>
        </div>
        <div className="grid w-full grid-cols-2 gap-2 sm:flex sm:w-auto sm:flex-wrap">
          {firstVisit && <button className="ui-btn ui-btn-primary min-h-10" disabled={disabled} onClick={previewShort}>
            <Play aria-hidden="true" size={15} />5 分钟练习
          </button>}
          <a href="#practice/goals:start" className={'ui-btn min-h-10 ' + (firstVisit ? '' : 'ui-btn-primary')}>
            <Target aria-hidden="true" size={15} />创建首个目标
          </a>
          <Extension name="english"><a href="#practice/english" className="ui-btn min-h-10"><BookOpen aria-hidden="true" size={15} />练英语</a></Extension>
          <Extension name="lab"><a href="#practice/lab" className="ui-btn min-h-10"><Code2 aria-hidden="true" size={15} />写代码</a></Extension>
          {!firstVisit && <a href="#practice/training" className="ui-btn">自由练习</a>}
        </div>
      </div>}
      {action.kind === 'return' && showSuggestion && <div className="space-y-2 rounded-xl bg-surface-subtle p-4">
        <h3 className="font-semibold">上次学习或安排在 {action.previous}</h3>
        <p>先预览 {shortBudget} 分钟的学习安排，或保留下方原预算。之前的计划和进度都会保留。</p>
        <button className="ui-btn ui-btn-primary" disabled={disabled} onClick={() => setBudget(shortBudget)}>恢复学习计划</button>
      </div>}
      {action.kind === 'return' && budget !== undefined && !draft && <p role="status" className="text-muted">
        正在预览恢复首日 · {budget ? budget + ' 分钟' : '不限时'}。<button className="underline" disabled={busy} onClick={cancel}>恢复原预算</button>
      </p>}
      {urgent && <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl bg-surface-subtle p-4">
        <p>到期复习预计还需 {action.review} 分钟，当前可分配 {action.remaining ?? 0} 分钟。也可以继续原任务。</p>
        <a href="#practice/review" className="ui-btn ui-btn-primary">重点复习</a>
      </div>}
      {action.kind === 'summary' && !preview && <div className="flex flex-wrap items-center gap-3 rounded-xl bg-surface-subtle p-4">
        <strong className="mr-auto">今天的安排已完成 · {completed} 项</strong>
        <a className="ui-btn ui-btn-primary" href="#practice/reports">查看今日总结</a>
        <a className="ui-btn" href="#practice/training">自由加练</a>
      </div>}
      {summary && <div role="status" className="space-y-2 rounded-lg border border-hairline p-3">
        <div className="flex flex-wrap items-center gap-2">
          <strong className="mr-auto break-words">{summary.done ? '已完成' : '停点已保存'} · {summary.title}</strong>
          <a className="underline" href={'#practice/reports:' + summary.id}>本次会话报告</a>
          <button className="ui-btn ui-btn-sm" onClick={() => setSummary(undefined)}>收起摘要</button>
        </div>
        {savedSession && <p className="text-muted">{modes[savedSession.mode]} · 累计学习 {clockText(savedSession.seconds)} · 休息 {clockText(savedSession.break)}</p>}
        {savedSession && !savedSession.done && !a.done[savedSession.task.id] && progress.scope &&
          <SessionReceipt session={savedSession} pending={!!progress.broken || progress.entries.some(e => e.ticket.change.point.session === savedSession.id)} />}
        {savedSession?.note && <p className="whitespace-pre-wrap break-words">{savedSession.note}</p>}
      </div>}
      {stale && <Notice tone="warn">{otherDay ? '规划日期或时区已变化。请先复制需要保留的内容，再取消预览。' :
        '计划或学习进度已有变化，原稿已保留。请核对差异后再确认调整。'}</Notice>}
      {stale && draft && !otherDay && a.plan && <PlanComparison key={comparisonKey} data={data} scope={progress.scope}
        draft={draft.plan} disabled={busy || loading || !!loadError} apply={applyComparison} refresh={() => refresh(n => n + 1)} revoke={clear} />}
      {a.merged && <Notice tone="warn">已合并多台设备的安排，请核对任务及预算后再确认。
        {!preview && <button className="ml-2 underline" disabled={disabled} onClick={adjust}>核对安排</button>}</Notice>}
      {!a.merged && (current || (!preview && next)) && <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl bg-surface-subtle p-3">
        <div className="min-w-0 space-y-1 break-words">
          <div className="text-xs text-muted">{current ? '上次停在 · ' + current.day.date : '下一项'} · 预计还需 {Math.max(0, (current?.task ?? next!).minutes - Math.floor((current?.seconds ?? 0) / 60))} 分钟</div>
          <span className="text-xs text-muted">{modes[current?.mode ?? selectedMode]}{!current && selectedMode === 'timed' && ' · 限时 ' + interval(next, selectedMode) + ' 分钟，开始后暂停不延时'}</span>
          <strong className="block text-base text-ink">{activeTask?.title}</strong>
          {activeGoal && <p className="text-xs text-muted">{activeGoal.title} · 已完成 {activeGoal.done}/{activeGoal.total} 步</p>}
          <p className="text-muted">{(current?.task ?? next!).source || (current?.task ?? next!).reason}</p>
          {current?.note && <p className="whitespace-pre-wrap text-ink">{current.note}</p>}
        </div>
        <div className="flex flex-wrap items-center gap-2">
        <button className={urgent ? 'ui-btn' : 'ui-btn ui-btn-primary'} disabled={disabled || blocked} onClick={() => current ? setRunning({ session: current, offset }) : begin(next!)}>
          <Play className="h-4 w-4"/>{blocked ? current?.done ? '完成待确认' : '停点待核对' : current ? '继续学习' : '开始学习'}
        </button>
        {!draft && <button className="ui-btn hidden sm:inline-flex" disabled={disabled} onClick={previewShort}>5 分钟练习</button>}
        {canSwitch && <button className="ui-btn" onClick={revealTasks}>换任务</button>}
        {!urgent && <a className="ui-btn" href="#practice/review">快速复习</a>}
        </div>
      </div>}
      {showSuggestion && (!firstVisit || expanded) && !retry && progress.scope && <StudyHandoff key={progress.scope} scope={progress.scope} sessions={sessions}
        entries={progress.entries} broken={progress.broken} disabled={disabled || a.merged || progress.saving}
        refresh={() => refresh(n => n + 1)} revoke={clear} resume={(session, offset) => setRunning({ session, offset })} />}
      {compact && <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="min-w-0 flex-1 break-words text-muted">{upcoming ? '接下来 · ' + upcoming.title : '完成后可查看今日总结'}</span>
        <button className="ui-btn" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>{expanded ? '收起安排' : '全部安排'}</button>
      </div>}
      {firstVisit && <button type="button" className="text-sm text-primary" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
        {expanded ? '收起更多安排' : '更多安排 · ' + (plan.items.length ? plan.items.length + ' 项推荐任务、' : '') + '自定时间和离线学习'}
      </button>}
      {!collapsed && (!firstVisit || expanded) && <>
      {firstVisit && <a href="#practice/training" className="ui-btn">自由练习</a>}
      {data.goals.length > 0 && <details>
        <summary className="cursor-pointer text-muted">目标进度 · {data.goals.length} 个进行中</summary>
        {data.goals.map(goal => <div key={goal.id} className="flex flex-wrap items-center gap-2 py-2">
          {/* 调整计划时避免误跳丢失待确认任务。普通浏览可直接查看该目标的路线和验收条件。 */}
          {draft ? <span className="min-w-0 flex-1 break-words">{goal.title}</span> :
            <a className="min-w-0 flex-1 break-words text-primary underline" href={'#practice/goals:' + goal.id}>{goal.title}</a>}
          {goal.total > 0 && <progress aria-label={goal.title} value={goal.done} max={goal.total} className="w-24" />}
          <span>{goal.done}/{goal.total} 步已完成</span>
        </div>)}
      </details>}
      {!a.merged && sessions.length > 1 && <details><summary className="cursor-pointer">其他停点（{sessions.length - 1}）</summary>
        {sessions.slice(1).map(s => <button key={s.id} className="block py-2 text-left underline" disabled={s.done || refused.has(s.id)} onClick={() => setRunning({ session: s, offset })}>{s.day.date} · {s.task.title} · {s.note || clockText(s.seconds)}</button>)}
      </details>}
      {a.plan && !preview && <div className="flex flex-wrap items-center gap-2">
        <span>已完成 {completed}/{a.plan.items.length}</span>
        <select className="ui-select" aria-label="专注模式" value={mode} onChange={e => { setMode(e.target.value as Focus['mode'] | ''); setWork(undefined) }}>
          <option value="">跟随目标 · {modes[data.goals.find(g => g.id === next?.goal)?.focus_mode || 'free']}</option>
          {Object.entries(modes).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
        </select>
        {(selectedMode === 'pomodoro' || selectedMode === 'timed') && <label>学习 <input className="ui-input w-20" type="number" min={1} max={1440} value={interval(next, selectedMode) || ''} onChange={e => setWork(+e.target.value)} /> 分</label>}
        {selectedMode === 'pomodoro' && <label>休息 <input className="ui-input w-16" type="number" min={1} max={60} value={rest} onChange={e => setRest(+e.target.value)}/> 分</label>}
        <button className="ui-btn ml-auto" disabled={disabled} onClick={adjust}>调整计划</button>
      </div>}
      <div className="flex flex-wrap items-center gap-2">
        <button className="ui-btn ui-btn-sm" disabled={disabled || a.merged} onClick={() => setChooseFocus(true)}>25 分钟专注</button>
        <span className="text-muted">可用时间</span>
        {!budgets.includes(plan.budget) && <span className="font-medium text-ink">{plan.budget} 分钟</span>}
        {budgets.map(b => <button key={b} aria-pressed={b === plan.budget} disabled={busy || stale || loading} className={'ui-btn ui-btn-sm ' + (b === plan.budget ? 'ui-btn-primary' : '')}
          onClick={() => draft ? edit({ ...draft.plan, budget: b, allow_over: false }) : setBudget(b)}>{b ? b + ' 分' : '不限时'}</button>)}
        <span className="text-muted">预计共 {used} 分钟</span>
      </div>
      {preview ? <DispatchEditor rules={rules} goals={data.goals} disabled={disabled} preview={() => void replan()}
        change={dispatch => edit({ ...plan, dispatch, reason: '调整今日调度权限和分配比例' })} />
        : <p className="text-xs text-muted">{modeNames[rules.mode]} · {plan.reason}</p>}
      {preview && !granted && <Notice tone="warn">请为全自动调度勾选至少一个正权重目标。</Notice>}
      {over > 0 && <Notice tone="warn">超出预算 {over} 分钟。{preview && <label><input type="checkbox" disabled={disabled} checked={plan.allow_over} onChange={e => edit({ ...plan, allow_over: e.target.checked })}/> 允许本次超时</label>}</Notice>}
      {!plan.items.length && !a.merged && <div className="space-y-2 rounded-lg bg-surface-subtle p-3">
        <p className="break-words text-muted" role="status">
          {draft ? '当前草案没有任务，可添加自由学习或取消预览。' :
            !preview ? '已采纳的计划没有任务，可调整计划或自由练习。' :
            data.proposal.deferred.length ? '暂缓 ' + data.proposal.deferred.length + ' 项 · ' + data.proposal.deferred[0].reason :
            emptySource ? emptyHints[emptySource] : '暂无可排任务，可以添加自由学习。'}
        </p>
        <div className="flex flex-wrap gap-2">
          <button className={action.kind === 'choose' && !draft ? 'ui-btn ui-btn-primary' : 'ui-btn'} disabled={disabled} onClick={enterFree}>安排自由学习</button>
          {!draft && <>
            {action.kind !== 'start' && <a href="#practice/training" className="ui-btn">自由练习</a>}
            {(emptySource === 'no_catalog' || emptySource === 'paid_only') && <a href="#practice/problems" className="ui-btn">查看题库</a>}
            {emptySource === 'unavailable' && <button className="ui-btn" disabled={loading} onClick={() => refresh(n => n + 1)}>重试读取题库</button>}
            {!current && !firstVisit && <button className="ui-btn hidden sm:inline-flex" disabled={disabled} onClick={previewShort}>5 分钟练习</button>}
          </>}
        </div>
      </div>}
      {density === 'pro' && !preview && plan.items.length > 0 && <div className="grid items-start gap-4 xl:grid-cols-[minmax(0,2fr)_minmax(14rem,1fr)]">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm tabular-nums">
            <caption className="pb-2 text-left font-medium text-ink">任务用时</caption>
            <thead className="text-xs text-muted"><tr><th scope="col">任务</th><th scope="col">预计</th><th scope="col">已学</th><th scope="col">状态</th></tr></thead>
            <tbody>{plan.items.map(t => <tr key={t.id} className="border-t border-hairline">
              <th scope="row" className="max-w-56 break-words py-2 pr-3 font-normal">{t.title}</th>
              <td className="whitespace-nowrap pr-3">{t.minutes} 分</td>
              <td className="pr-3">{clockText(a.task_seconds[t.id] ?? 0)}</td>
              <td className="whitespace-nowrap">{a.done[t.id] ? '完成' : a.started[t.id] ? '进行中' : '待开始'}</td>
            </tr>)}</tbody>
          </table>
        </div>
        <aside className="space-y-2 rounded-xl bg-surface-subtle p-3">
          <strong>今日预算</strong>
          <p>{plan.budget ? '剩余 ' + clockText(Math.max(0, plan.budget * 60 - a.seconds)) : '不限时'} · {completed}/{plan.items.length} 项已完成</p>
          {plan.budget > 0 && <progress className="w-full" aria-label="已用预算" value={Math.min(a.seconds, plan.budget * 60)} max={plan.budget * 60}/>}
          <p className="text-xs text-muted">今日总时长按规划时区计算，重叠时段只计一次。单项显示该任务累计时长。</p>
        </aside>
      </div>}
      <ol ref={taskList} tabIndex={-1} aria-label="今日任务" className="divide-y divide-hairline">
        {plan.items.map((t, i) => {
          const canRemove = movable(t)
          return <li key={t.id || t.ref} className="flex flex-wrap items-center gap-3 py-3">
            <span className="text-muted tabular-nums">{i + 1}</span>
            <div className="min-w-0 flex-1 basis-48 break-words">
              <span className="font-medium text-ink">{t.title} · {t.minutes} 分</span>
              <div className="mt-1 text-xs text-muted">{[t.reason, t.source].filter(Boolean).join(' · ')}</div>
              {preview && !t.locked && savedLocks.has(t.id) && !a.started[t.id] &&
                <p className="mt-1 text-xs text-muted">确认解锁后可再次调整位置或移出。</p>}
            </div>
            {data.records?.[t.id] && <RecordInfo record={data.records[t.id]} state={sources} />}
            {a.done[t.id] ? <Tag>已完成</Tag> : a.started[t.id] && <Tag>已开始</Tag>}
            {preview ? <div className="flex gap-1">
              <button className="ui-btn ui-btn-sm" disabled={disabled} aria-label={t.locked ? '解锁任务' : '锁定任务'} onClick={() => replace(plan.items.map(v => v === t ? { ...t, locked: !t.locked } : v))}>{t.locked ? <Lock size={14}/> : <Unlock size={14}/>}</button>
              <button className="ui-btn ui-btn-sm" disabled={disabled || !canRemove || !movable(plan.items[i - 1])} aria-label="上移" onClick={() => move(i, -1)}><ArrowUp size={14}/></button>
              <button className="ui-btn ui-btn-sm" disabled={disabled || !canRemove || !movable(plan.items[i + 1])} aria-label="下移" onClick={() => move(i, 1)}><ArrowDown size={14}/></button>
              <button className="ui-btn ui-btn-sm" disabled={disabled || !canRemove} aria-label="从今天移除" onClick={() => replace(plan.items.filter(v => v !== t))}><Trash2 size={14}/></button>
            </div> : <>
              {t.locked && <Lock size={14} aria-label="已锁定"/>}
              {!a.done[t.id] && data.calendar && <button className="ui-btn ui-btn-sm" disabled={disabled} aria-expanded={booking === t.id}
                onClick={() => setBooking(booking === t.id ? '' : t.id)}>安排日程</button>}
              {source(t) && <button className="ui-btn ui-btn-sm" onClick={source(t)}>{data.records?.[t.id] ? '打开关联记录' : '打开练习'}</button>}
              {!a.done[t.id] && <button className="ui-btn ui-btn-sm" disabled={disabled || a.merged} onClick={() => begin(t)}>{a.started[t.id] ? '继续' : '开始'}</button>}
            </>}
            {!preview && data.calendar && booking === t.id && !a.done[t.id] &&
              <StudyCalendar key={a.version} task={t} day={a.day} version={a.version} close={() => setBooking('')} />}
          </li>
        })}
      </ol>
      {!preview && !data.calendar && <p className="text-xs text-muted">日程排期未启用，仍可直接开始学习。</p>}
      {preview && <>
        <form className="flex flex-wrap items-center gap-2" onSubmit={e => {
          e.preventDefault()
          if (disabled || !title.trim()) return
          replace([...plan.items, { id: '', kind: 'manual', ref: newID(), title: title.trim(), reason: '自由学习', minutes, locked: false }])
          setTitle('')
        }}>
          <input ref={freeTitle} className="ui-input min-w-0 flex-1" aria-label="自由学习内容" placeholder="添加一项自由学习" maxLength={180} value={title} onChange={e => setTitle(e.target.value)}/>
          <label><input type="number" min={1} max={1440} required className="ui-input w-20" value={minutes} onChange={e => setMinutes(+e.target.value)}/> 分</label>
          <button className="ui-btn" disabled={disabled || !title.trim()}>加入计划</button>
        </form>
        {a.plan && !stale && <section aria-label="待确认的计划差异" className="space-y-2 rounded-lg bg-surface-subtle p-3">
          <strong>{plan.reason}</strong>
          <PlanDiff before={a.plan} after={plan} goals={data.goals} />
        </section>}
        <div className="flex flex-wrap items-center gap-2">
          <button className={showSuggestion && ['start', 'return', 'review', 'resume'].includes(action.kind) ? 'ui-btn' : 'ui-btn ui-btn-primary'} disabled={disabled || !granted || (!a.plan && !plan.items.length) || (over > 0 && !plan.allow_over)}
            onClick={() => void submit({ id: draft?.id ?? newID(), day: a.day, plan })}>{a.plan ? '确认调整' : '采纳计划'}</button>
          {(a.plan || draft || zone || budget !== undefined) && <button className="ui-btn" disabled={busy} onClick={cancel}>取消预览</button>}
          <span className="text-xs text-muted">确认后按 {a.day.zone} 规划，历史日期保留。</span>
        </div>
      </>}
      {preview && data.proposal.deferred.length > 0 && <details><summary className="cursor-pointer text-muted">暂缓的任务（{data.proposal.deferred.length}）</summary>
        {data.proposal.deferred.map(({ can_add, ...t }) => <div key={t.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
          <span>{t.title} · {t.minutes} 分 · {t.reason}</span>
          {can_add && !plan.items.some(item => item.id === t.id) && <button className="ui-btn ui-btn-sm" disabled={disabled} onClick={() => replace([...plan.items, t])}>仍然加入</button>}
        </div>)}
      </details>}
      {progress.protectedCopy && workspace.current && <ReviewDownloads owner={workspace.current} />}
      {progress.protectedCopy && progress.scope && <OfflineSetup key={progress.scope} scope={progress.scope} />}
      {progress.protectedCopy && !zone && <StudyDownloads key={a.day.date + a.day.zone + !!progress.copy}
        data={data} offset={offset} progress={progress} />}
      {a.sessions.length > 0 && <details><summary className="cursor-pointer text-muted">专注记录与停点笔记（{a.sessions.length}）</summary>
        {a.sessions.map(s => <div className="space-y-1 border-b border-hairline py-2" key={s.id}>
          <div>{s.task.title} · {s.day.date} · {modes[s.mode]} · 有效学习 {clockText(s.seconds)} · 休息 {clockText(s.break)} · 前台停留 {s.visible_seconds ? clockText(s.visible_seconds) : '无记录'} {s.done && '· 已完成'} <a href={'#practice/reports:' + s.id} className="underline">查看会话报告</a></div>
          {s.note && <p className="whitespace-pre-wrap break-words text-muted">{s.note}</p>}
          {!!s.ink?.length && <FocusInk ink={s.ink} />}
          {s.notes && <details><summary className="cursor-pointer">之前保存的停点</summary>
            {s.notes.map((note, i) => <p className="whitespace-pre-wrap break-words py-1 text-muted" key={i}>{note}</p>)}
          </details>}
        </div>)}
      </details>}
      {(a.history.length > 1 || a.merged) && !stale && <PlanComparison key={comparisonKey} data={data} scope={progress.scope}
        disabled={disabled || !!draft} apply={applyComparison} refresh={() => refresh(n => n + 1)} revoke={clear} />}
      <details><summary className="cursor-pointer text-muted">规划时区</summary>
        <div className="mt-2 flex flex-wrap gap-2">
          <input className="ui-input" aria-label="规划时区" placeholder={a.day.zone} value={zoneInput} onChange={e => setZoneInput(e.target.value)} />
          <button className="ui-btn" disabled={busy || !!draft} onClick={() => { setError(''); setZone(zoneInput.trim() || deviceZone); setBudget(plan.budget) }}>预览此时区</button>
        </div>
      </details>
      </>}
    </div>
  </Card>
}
