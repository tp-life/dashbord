// 专注视图提交前台观察和已核对的后台课程播放区间。长时间无交互、挂起和切换模块均不能自动获得有效时长。
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { FocusInput } from './FocusTools'
import { cycleLeft } from './focusClock'
import { usePanelSize } from './focusPanels'
import { FocusAmbient } from './FocusAmbient'
import { FocusInk } from './FocusInk'
import { useFocusTutor } from './FocusTutor'
import { backgroundPlayback, focusPlayer } from './focusPlayback'
import { FocusRoute, type FocusPlan } from './FocusRoute'
import { useFocusNote, type NoteAccess } from './FocusNote'
import { FocusReading, type FocusLibrary } from './FocusReading'
import { acceptsStudyKey } from './studyKeys'
import { Card, Notice } from './runtime'
import { errText, newID } from './shared'
import type { Point } from './studyProgress'
import { clockText, type FocusBookmark, type Session, type Span, type StudyData, type Task } from './study'

/** 运行态只存在当前标签页。停点与已确认区间通过学习事件跨端恢复。 */
type Timer = {
  running: boolean; from: number; last: number; rest: boolean; activity: number
  workSeconds: number; restSeconds: number; note: string; savedNote: string; pending: Point[]; queued: boolean; sending: boolean
}

/** StudyFocus 接收选中的会话、服务端校时差（毫秒）、停点写入函数、本会话待交数量、离线标志、退出回调、可选的当前目标、已采纳路线与上一步沉浸状态、笔记授权及可选阅读库、来源导航与锁屏回调。返回计时面板，保存失败保留待发内容。 */
export function StudyFocus({ goal, startImmersed, plan, noteAccess, session, offset, save, waiting, offline, protectedCopy, onExit, open, lock, reading }: {
  goal?: StudyData['goals'][number]
  startImmersed?: boolean
  plan?: FocusPlan
  noteAccess: NoteAccess
  reading?: FocusLibrary
  session: Session; offset: number; onExit: (done: boolean, queued: boolean) => void;
  save: (point: Point, title: string) => Promise<boolean>; waiting: number; offline: boolean; protectedCopy: boolean; open?: () => void; lock?: () => void
}) {
  const [, redraw] = useState(0)
  const [positions, remember] = useState<FocusBookmark[]>(() =>
    session.bookmark ? [session.bookmark, ...(session.previous_bookmarks ?? [])] : [])
  const bookmark = positions[0]
  const [ink, setInk] = useState(session.ink ?? [])
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  const [help, showHelp] = useState(false)
  const [immersed, immerse] = useState(startImmersed ?? session.mode === 'deep')
  const [showText, read] = useState(false)
  const [showNote, edit] = useState(true)
  const [split, resize] = usePanelSize('split', 60, 35, 75)
  const panel = useRef<HTMLDivElement>(null)
  const background = useRef<ReturnType<typeof backgroundPlayback> | undefined>(undefined)
  const note = useRef<HTMLTextAreaElement>(null)
  // 顶层展示保留同一棵组件树。收起、切换布局时不卸载计时器，也不丢失读到的行号或正在输入的笔记。
  useLayoutEffect(() => {
    const host = panel.current
    if (!immersed || !host) return
    const prior = document.activeElement
    const siblings: HTMLElement[] = []
    // 页面可能位于带变换的容器里；浏览器支持时使用顶层显示，旧浏览器仍可使用固定定位。
    if (typeof host.showPopover === 'function') {
      host.setAttribute('popover', 'manual')
      host.showPopover()
    }
    for (let child: HTMLElement | null = host; child?.parentElement && child !== document.body; child = child.parentElement) {
      for (const other of child.parentElement.children) {
        if (other !== child && other instanceof HTMLElement && !other.inert) {
          other.inert = true
          siblings.push(other)
        }
      }
    }
    host.focus({ preventScroll: true })
    return () => {
      if (host.hasAttribute('popover')) {
        if (host.matches(':popover-open')) host.hidePopover()
        host.removeAttribute('popover')
      }
      for (const other of siblings) other.inert = false
      if (prior instanceof HTMLElement && prior.isConnected) prior.focus({ preventScroll: true })
    }
  }, [immersed])
  const [busy, setBusy] = useState(false)
  /** now 无参数，返回校正后的服务器秒数，后台计时器节流不会影响限时截止点。 */
  const now = () => Math.floor((Date.now() + offset) / 1000)
  const deadline = session.mode === 'timed' ? session.started + session.work * 60 : Infinity
  const foreground = useRef({ from: document.hidden ? 0 : now(), last: now(), seconds: session.visible_seconds ?? 0 }).current
  const timer = useRef<Timer>({
    running: !document.hidden && now() < deadline, from: now(), last: now(), rest: false, activity: now(),
    workSeconds: session.seconds, restSeconds: session.break, note: session.note, savedNote: session.note,
    pending: [], sending: false, queued: false,
  }).current

  /** toggleReading 无参数，打开时才请求解锁本机阅读副本，收起保留选行，无返回值。目录和授权失败由阅读区显示。 */
  function toggleReading() {
    if (!showText) reading?.activate?.()
    read(!showText)
  }

  /** dragSplit 接收分隔条的指针移动事件 e（React.PointerEvent），在指针捕获期间调整阅读区占比，无返回值。
   * 按剩余内容区测量，排除左侧路线和分隔条本身。窗口切换、取消触摸或控件卸载由浏览器释放捕获。
   */
  function dragSplit(e: React.PointerEvent<HTMLDivElement>) {
    const handle = e.currentTarget
    const box = handle.parentElement?.getBoundingClientRect()
    if (!handle.hasPointerCapture(e.pointerId) || !box || box.width <= handle.offsetWidth) return
    const ratio = (e.clientX - box.left - handle.offsetWidth / 2) / (box.width - handle.offsetWidth)
    resize(Math.min(75, Math.max(35, Math.round(ratio * 100))))
  }

  /** append 接收已经明确选择的标疑位置、回答或摘录 value，返回追加是否成功。超长时整段拒绝，不截断原笔记。
   * 新内容与手动输入共用加密待交和停点同步。请求中不改写正在保存的版本，失败时由调用处保留选择。
   */
  function append(value: string) {
    if (timer.sending || error) return false
    const next = [timer.note, value].filter(Boolean).join('\n')
    if (next.length > 4000) { setNotice('停点笔记空间不足，请先整理原笔记。'); return false }
    timer.note = next
    timer.activity = now()
    edit(true)
    redraw(n => n + 1)
    // 等待收起中的编辑器完成布局，再将输入焦点放在新增内容末尾。
    requestAnimationFrame(() => {
      note.current?.focus()
      note.current?.setSelectionRange(next.length, next.length)
    })
    return true
  }

  /** question 接收材料题名 title 与原行号 line，仅追加标疑位置，无返回值。正文不会随标疑上传。 */
  function question(title: string, line: number) {
    append('【待核对】' + title + ' · 第 ' + line + ' 行 · ')
  }

  /** flush 无参数，按原顺序持久化待确认停点，返回是否可离开。失败保留原操作号，回执待确认时仅报告已暂存。 */
  async function flush(): Promise<boolean> {
    if (timer.sending) return false
    timer.sending = true
    setBusy(true)
    try {
      while (timer.pending.length) {
        timer.queued = await save(timer.pending[0], session.task.title)
        timer.pending.shift()
      }
      setError('')
      return true
    } catch (e) {
      setError(errText(e, '保存失败'))
      checkpoint()
      timer.running = false
      return false
    } finally {
      timer.sending = false
      setBusy(false)
    }
  }

  /** annotate 接收一笔坐标、待撤销编号或本次专注的资料定位，无返回值。先入与文本相同的待交队列，连续落笔由同一个发送循环串行处理。
   * 笔划只表示批注，不生成有效时长、评分或已完成记录。请求失败后保留原操作号供重试。
   */
  function annotate(change: { ink?: number[]; erase?: string; bookmark?: FocusBookmark }) {
    const id = newID()
    const xy = change.ink
    if (change.bookmark) {
      // 先保留本机顺序，等回执刷新后再按服务端事件重建。选择旧位置阅读本身不写入停点。
      const mark = change.bookmark
      remember(previous => [mark, ...previous])
      setNotice('本次专注已选择' + (change.bookmark.line ? '第 ' + change.bookmark.line + ' 行' : '播放位置') + '，回到资料列表可继续。')
    } else setInk(old => xy ? [...old, { id, xy }] : old.filter(v => v.id !== change.erase))
    timer.activity = now()
    timer.pending.push({ id, day: session.day, point: { session: session.id, spans: [], done: false, ...change } })
    void flush()
  }

  /** checkpoint 接收是否完成和观察截止秒，截取上一次未提交的部分，无返回值。休眠导致的长跳跃最多计到上次观察。 */
  function checkpoint(done = false, until = now()) {
    // 后台退出、另存笔记与卸载可能发生在两次采样之间，只结算已经核对的部分。
    // 按钮保存与定时采样可能交错。统一在记账入口截断本轮，避免到点后的一次点击把尾秒挪到下一轮。
    const accrued = timer.rest ? timer.restSeconds : timer.workSeconds
    const roundEnd = timer.from + cycleLeft(session, timer.rest, accrued)
    const idleEnd = timer.rest ? Infinity : timer.activity + 300
    const observed = background.current || until < timer.last || until - timer.last > 10 ? timer.last : until
    const to = Math.min(deadline, roundEnd, idleEnd, observed)
    const spans: Span[] = []
    if (timer.running && to > timer.from) {
      spans.push({ from: timer.from, to, rest: timer.rest })
      if (timer.rest) timer.restSeconds += to - timer.from
      else timer.workSeconds += to - timer.from
    }
    if (timer.running && to === roundEnd) {
      timer.running = false
      setNotice(timer.rest ? '休息结束，准备开始下一轮。' : '本轮已完成，建议休息。')
    }
    timer.from = Math.max(timer.from, to)
    const note = timer.note === timer.savedNote ? undefined : timer.note
    // 只计已观察到的前台秒数。挂起、后台和不连续的时钟间隔由采样器断开，不能把中间空档算成停留。
    const visible = foreground.from && foreground.last > foreground.from
      ? { from: foreground.from, to: foreground.last, rest: false } : undefined
    if (visible) {
      foreground.seconds += visible.to - visible.from
      foreground.from = visible.to
    }
    if (!visible && !spans.length && note === undefined && !done) return
    timer.pending.push({ id: newID(), day: session.day, point: { session: session.id, note, spans, visible, done } })
    timer.savedNote = timer.note
  }

  /** pause 接收暂停原因，立即停止本地观察并异步保存。失败时保留原队列，用户可以重新发送。 */
  function pause(reason: string) {
    checkpoint()
    timer.running = false
    setNotice(reason)
    void flush()
  }

  /** resume 接收是否进入休息段，重置观察起点，无返回值。休息只在用户明确开始后计入。 */
  function resume(rest: boolean) {
    if (now() >= deadline || timer.pending.length || now() < timer.from) return
    timer.rest = rest
    timer.from = timer.activity = timer.last = now()
    timer.running = true
    setNotice('')
    redraw(v => v + 1)
  }

  /** retry 无参数，重发之前的完整操作，返回完成信号。完成任务的回执丢失时，成功重试也应返回计划。 */
  async function retry() {
    const completed = timer.pending.some(change => 'point' in change && change.point.done)
    if (await flush() && completed) onExit(true, timer.queued)
  }

  /** leave 接收完成标记及可选的来源导航。等待所有原操作落盘或确认后再退出，失败时留在面板重试。 */
  async function leave(done: boolean, navigate?: () => void) {
    checkpoint(done)
    timer.running = false
    if (await flush()) {
      onExit(done, timer.queued)
      navigate?.()
    }
  }

  /** persist 无参数，异步确认本次选段对应的停点，返回是否可读取已保存版本。断网或未确认时不发出外部写入。 */
  async function persist() {
    if (timer.sending || offline || error) return false
    checkpoint()
    // 没有新操作时以当前会话队列为准，旧请求可能已经补交。新操作则必须收到本次回执，不能依赖渲染前的待交数量。
    if (!timer.pending.length) return waiting === 0
    return await flush() && !timer.queued
  }

  const [moving, setMoving] = useState(false)
  const switching = useRef<AbortController | undefined>(undefined)
  // 离开工作区时取消尚在核对的切换。保存原停点的操作仍须完成，避免网络回执迟到后另开新任务。
  useEffect(() => () => switching.current?.abort(), [])
  /** switchTask 接收已预选的目标任务，异步保存当前停点并请求切换，无返回值。
   * 保存前停止观察，不把等待网络计入学习。失败或仅本机暂存时保留原会话，用户可重试或恢复计时。
   */
  async function switchTask(task: Task) {
    if (switching.current || blocked || !plan?.move || offline || waiting || !navigator.onLine) return
    const request = switching.current = new AbortController()
    setMoving(true)
    checkpoint()
    timer.running = false
    setNotice('正在保存停点并核对目标任务…')
    try {
      if (timer.pending.length && (!await flush() || timer.queued)) {
        setNotice('当前停点尚未确认，请保存后重试切换。')
        return
      }
      if (!request.signal.aborted) await plan.move(task, immersed, request.signal)
    } catch (e) {
      setNotice(errText(e, '暂时无法切换，停点已保存。'))
    } finally {
      switching.current = undefined
      setMoving(false)
    }
  }
  const publication = useFocusNote({ session, text: timer.note, editor: note, offline, disabled: moving || busy || !!error || waiting > 0,
    persist, access: { ...noteAccess, open: noteAccess.open && (id => void leave(false, () => noteAccess.open?.(id))) } })
  const blocked = moving || busy || !!error || publication.busy
  const tutor = useFocusTutor({ goal, session, offset, editor:note, note:timer.note, access:noteAccess, reading,
    offline, disabled:blocked, waiting, persist, append })
  const showSide = showNote || tutor.open

  useEffect(() => {
    /** activity 无参数，只刷新前台交互时间，不自动恢复已暂停的会话。 */
    const activity = () => { timer.activity = now() }
    /** stopPlayback 无参数，结束后台观察并提交最后确认的秒数，无返回值。中断后即使媒体自行恢复也不会重启学习计时。 */
    function stopPlayback() {
      const observer = background.current
      if (!observer) return
      observer.release()
      if (timer.running) pause('后台播放已中断，请确认后继续学习。')
      background.current = undefined
    }
    /** hide 无参数，按可见性切换一次观察方式，无返回值。前台与后台以同一停点分界，未验证的尾段不并入前台。 */
    function hide() {
      const at = now()
      if (!document.hidden) foreground.last = foreground.from = Math.max(at, foreground.last)
      if (document.hidden) {
        if (foreground.from && at >= foreground.last && at - foreground.last <= 10) foreground.last = at
        if (background.current) return
        // 先处理计时到期，再封存页面可见区间。只要转入后台，下一轮都不能重复结算这段前台时间。
        if (timer.running) tick()
        checkpoint(false, at)
        foreground.from = 0
        if (timer.pending.length) void flush()
        if (!timer.running) return
        const media = focusPlayer(panel.current)
        if (!media || timer.rest || at >= deadline) {
          pause('已切到后台，返回后可继续。')
          return
        }
        // 前台已固化，共用同一轮番茄钟与截止点，切后台不能重置轮次。
        timer.last = at
        background.current = backgroundPlayback(media, at, stopPlayback)
        if (timer.pending.length) void flush()
      } else if (background.current) {
        tick()
        background.current?.release()
        background.current = undefined
        if (timer.running) {
          checkpoint(false, timer.last)
          timer.from = timer.last = timer.activity = at
          if (timer.pending.length) void flush()
        }
      }
    }
    let previous: { media: HTMLMediaElement; position: number } | undefined
    /** playheadMoved 无参数，返回前台课程是否连续推进。切换文件、跳播和静止画面不作为持续活动，读取失败时沿用空闲规则。 */
    function playheadMoved() {
      const media = focusPlayer(panel.current)
      const last = previous
      previous = media && { media, position: media.currentTime }
      if (!media || media !== last?.media) return false
      const delta = (media.currentTime - last.position) / media.playbackRate
      return delta > 0 && delta < 2
    }
    /** tick 无参数，根据绝对秒采样。番茄钟到点后等待确认，不把离开的时间归为休息。 */
    const tick = () => {
      const current = now()
      if (!document.hidden && foreground.from) {
        if (current < foreground.last || current - foreground.last > 10) {
          // 时钟跳变不补算未观察到的秒数，暂停中的停留也需要交给同一发送队列。
          checkpoint(false, foreground.last)
          if (timer.pending.length) void flush()
          // 回拨期间等待时钟追上最近一次采样，避免重复累计已结算的前台时间。
          foreground.from = Math.max(current, foreground.last)
        }
        foreground.last = Math.max(current, foreground.last)
        if (!timer.running && current - foreground.from >= 60 && !timer.sending) {
          checkpoint()
          void flush()
        }
      }
      const observed = background.current?.through(panel.current, current)
      if (background.current && (!timer.running || observed === undefined || current - timer.last > 10)) {
        stopPlayback()
        return
      }
      const at = observed ?? current
      // 只要课程仍在实际推进，长时间听课也无需每五分钟点一次确认。前台暂停仍允许正常整理笔记。
      if (timer.running && (observed !== undefined || playheadMoved())) timer.activity = at
      // 暂停时仍可整理笔记。沿用相同的静默间隔，只生成笔记停点，不增加休息或专注时长。
      if (!timer.running && timer.note !== timer.savedNote && at - timer.activity >= 3 && !timer.sending) {
        checkpoint()
        void flush()
      }
      if (timer.running) {
        if (at < timer.last || at - timer.last > 10) {
          pause('时钟变化或设备挂起，已暂停计时，请核对时间后继续。')
        } else {
          timer.last = at
          const remaining = cycleLeft(session, timer.rest, timer.rest ? timer.restSeconds : timer.workSeconds)
          // 正常休息本来就不要求持续操作。同秒到达轮次终点和空闲上限时优先显示轮次结果。
          if (at >= deadline) pause('限时已到，可整理停点或结束任务。')
          else if (at - timer.from >= remaining && (timer.rest || timer.from + remaining <= timer.activity + 300)) {
            checkpoint(false, at)
            void flush()
          } else if (!timer.rest && at - timer.activity >= 300) pause('已暂停计时。还在学习吗？')
          else if (at - timer.from >= 60 || (timer.note !== timer.savedNote && at - timer.activity >= 3)) {
            checkpoint()
            void flush()
          }
        }
      }
      redraw(v => v + 1)
    }
    timer.running = !document.hidden && now() < deadline
    const id = window.setInterval(tick, 1000)
    document.addEventListener('visibilitychange', hide)
    window.addEventListener('keydown', activity)
    window.addEventListener('pointerdown', activity)
    // 正文分页和恢复停点也会产生滚动事件。只把用户滚轮及触屏交互计入活跃，避免程序滚动刷新空闲上限。
    window.addEventListener('wheel', activity, { passive: true })
    window.addEventListener('touchmove', activity, { passive: true })
    return () => {
      window.clearInterval(id)
      document.removeEventListener('visibilitychange', hide)
      window.removeEventListener('keydown', activity)
      window.removeEventListener('pointerdown', activity)
      window.removeEventListener('wheel', activity)
      window.removeEventListener('touchmove', activity)
      checkpoint()
      background.current?.release()
      background.current = undefined
      timer.running = false
      if (timer.pending.length) void flush()
    }
  }, [session.id])

  useEffect(() => {
    /** onKey 接收键盘事件，无返回值。退出与按钮共用保存逻辑，提交中或失败时保留原界面。 */
    function onKey(e: KeyboardEvent) {
      if (!acceptsStudyKey(e)) return
      if (e.key === '?') {
        e.preventDefault()
        showHelp(v => !v)
      } else if (e.key === 'Escape') {
        e.preventDefault()
        if (help) showHelp(false)
        else if (publication.busy || switching.current) return
        else if (publication.cancel) { publication.cancel(); edit(true) }
        else if (tutor.open) tutor.show(false)
        else if (immersed) immerse(false)
        else if (!timer.sending && !error) void leave(false)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [help, immersed, error, timer, onExit, publication.busy, publication.cancel, tutor.open])

  const delta = timer.running ? Math.max(0, Math.min(deadline, timer.last) - timer.from) : 0
  const seconds = timer.workSeconds + (timer.rest ? 0 : delta)
  const rest = timer.restSeconds + (timer.rest ? delta : 0)
  const elapsed = timer.rest ? rest : seconds
  const roundLeft = cycleLeft(session, timer.rest, elapsed)
  const restLeft = cycleLeft(session, true, rest)
  const finished = !timer.running && elapsed > 0 && roundLeft === (timer.rest ? session.rest : session.work) * 60
  const display = session.mode === 'timed' ? deadline - now() : session.mode === 'pomodoro'
    ? finished ? 0 : roundLeft : seconds
  // 在现有五分钟阈值之前预留半分钟。未确认时按原规则暂停，限时截止点始终取开卷时间。
  const idle = timer.running && !timer.rest && timer.last - timer.activity >= 270 && now() < deadline
  return <div ref={panel} tabIndex={-1} aria-label="专注学习" role="region"
    className={immersed ? 'fixed inset-0 z-50 m-0 h-dvh max-h-none w-full max-w-none overflow-auto overscroll-contain border-0 bg-surface p-3 text-ink md:p-8' : 'min-w-0'}>
    <Card title={session.task.title} description={[session.task.reason, session.task.source].filter(Boolean).join(' · ')}>
      <div className="@container/desk space-y-4">
        <div className={'flex flex-wrap items-center gap-4 ' + (immersed ? 'sticky top-0 z-10 bg-surface py-2' : '')}>
          <strong className="text-4xl font-semibold tabular-nums text-ink">{clockText(display)}</strong>
          <div className="text-sm text-muted">{timer.running ? timer.rest ? '正在休息' : '正在专注' : '已暂停'} · 页面停留 {clockText(foreground.seconds + (foreground.from ? foreground.last - foreground.from : 0))} · 已学习 {clockText(seconds)} · 休息 {clockText(rest)}
            {session.mode === 'timed' && <div>限时训练 · 暂停和切换页面不会延长时限</div>}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button className="ui-btn ui-btn-sm" aria-pressed={immersed} onClick={() => immerse(!immersed)}>{immersed ? '退出沉浸' : '沉浸学习'}</button>
          {reading && <button className="ui-btn ui-btn-sm" aria-expanded={showText} onClick={toggleReading}>{showText ? '收起资料' : '阅读资料'}</button>}
          <button className="ui-btn ui-btn-sm" aria-expanded={showNote} onClick={() => edit(!showNote)}>{showNote ? '收起笔记' : '展开笔记'}</button>
          <button className="ui-btn ui-btn-sm" aria-expanded={tutor.open} onClick={() => tutor.show(!tutor.open)}>{tutor.open ? '收起导师' : '请教导师'}</button>
          {showText && showSide && <div className="hidden items-center gap-2 text-xs text-muted @min-[42rem]/desk:flex">资料宽度
            <input type="range" min={35} max={75} value={split} aria-label="资料面板宽度" onChange={e => resize(Number(e.target.value))} />
            <button type="button" className="underline" onClick={() => resize(60)}>恢复</button>
          </div>}
          <button className="ui-btn ui-btn-sm" aria-expanded={help} onClick={() => showHelp(v => !v)}>快捷键 ?</button>
        </div>
        <FocusAmbient session={session.id} />
        {help && <p className="text-sm text-muted">按 ? 显示或隐藏帮助。左右方向键预选上一步或下一步，确认后才切换。Esc 依次关闭帮助、取消切换或另存、收起导师、退出沉浸、保存停点并退出。输入时请使用页面按钮。</p>}
        {idle && <div role="status" className="flex flex-wrap items-center gap-2 rounded-lg border border-hairline p-3 text-sm">
          还在学习吗？无操作将在五分钟时暂停计时。
          <button className="ui-btn ui-btn-sm" onClick={() => { timer.activity = now(); redraw(n => n + 1) }}>我在学习</button>
        </div>}
        {(offline || waiting > 0) && <p role="status" className="text-sm text-muted">
          {offline && '离线学习 · '}{waiting ? waiting + ' 条停点已加密，待服务器确认' : protectedCopy ? '停点将保存在本机，联网后补交' : '当前无法加密暂存，请保持此页并联网保存'}
        </p>}
        {bookmark && !showText && reading && <button className="ui-btn ui-btn-sm" onClick={toggleReading}>
          本次专注停点 · {bookmark.line ? '第 ' + bookmark.line + ' 行' : clockText(Math.floor((bookmark.at_ms ?? 0) / 1000))}
        </button>}
        {notice && <p role="status" className="text-sm text-muted">{notice}</p>}
        <div className="flex min-w-0 flex-wrap items-start gap-4">
          {plan && <FocusRoute plan={plan} session={session} shortcuts={!help} disabled={blocked || !!waiting || !!publication.cancel}
            choose={task => void switchTask(task)} />}
          <div className="@container/panes min-w-0 flex-1">
            <div className="flex min-w-0 flex-col gap-y-4 @min-[42rem]/panes:flex-row">
              {reading && <section aria-label="专注阅读" hidden={!showText} className="min-w-0 @min-[42rem]/panes:min-w-[17rem]" style={{ flex: showSide ? split : 1 }}>
                <FocusReading positions={positions} pin={value => annotate({ bookmark: value })} visible={showText} task={session.task} reading={reading} markQuestion={question} excerpt={append} ask={tutor.selectReading} disabled={blocked} />
              </section>}
              {/* 键盘和辅助技术使用上方原生滑杆。这里提供同一操作的鼠标与触屏拖动，双击恢复默认比例。 */}
              {showText && showSide && <div aria-hidden="true" title="拖动调整资料宽度，双击恢复"
                className="group hidden w-4 shrink-0 cursor-col-resize touch-none select-none justify-center @min-[42rem]/panes:flex"
                onPointerDown={e => { if (e.isPrimary && e.button === 0) e.currentTarget.setPointerCapture(e.pointerId) }}
                onPointerMove={dragSplit} onDoubleClick={() => resize(60)}>
                <div className="w-px bg-hairline group-hover:bg-primary group-active:bg-primary" />
              </div>}
              <div hidden={!showSide} className="min-w-0 space-y-3 text-sm text-ink @min-[42rem]/panes:min-w-[17rem]" style={{ flex: showText ? 100 - split : 1 }}>
                {tutor.panel}
                <div hidden={!showNote}>
                  <label>停点笔记
                    <textarea ref={note} className="ui-textarea mt-2 w-full" rows={showText ? 10 : 4} maxLength={4000} placeholder="读到哪一节？还没弄清什么？下次先做哪一步？"
                      value={timer.note} disabled={moving || busy || publication.busy} onChange={e => { timer.note = e.target.value; timer.activity = now(); redraw(v => v + 1) }} />
                  </label>
                  <FocusInput photo append={append} disabled={!showNote || moving || !!error || publication.busy} />
                  {!!session.notes?.length && <details className="my-2">
                    <summary className="cursor-pointer">核对之前的停点笔记（{session.notes.length}）</summary>
                    <p className="text-xs text-muted">包含其他设备保存的内容。仅在选择追加后才会写入当前笔记。</p>
                    <div className="max-h-64 overflow-y-auto">
                      {session.notes.slice().reverse().map((value, i) => <div key={i} className="space-y-1 border-b border-hairline py-2">
                        <p className="whitespace-pre-wrap break-words">{value}</p>
                        <button type="button" className="ui-btn min-h-11" disabled={blocked} onClick={() => append(value)}>追加到当前笔记</button>
                      </div>)}
                    </div>
                  </details>}
                  <FocusInk ink={ink} save={annotate} disabled={moving || !!error || publication.busy} />
                  {publication.panel}
                </div>
              </div>
            </div>
          </div>
        </div>
        {error && <Notice tone="error">{error} · 请保留此页，<button className="underline" disabled={busy} onClick={() => void retry()}>重新保存</button></Notice>}
        <div className="flex flex-wrap gap-2">
          {timer.running ? <button className="ui-btn" onClick={() => pause('暂停期间不计学习时长。')}>暂停</button> :
            now() < deadline && <button className="ui-btn ui-btn-primary" disabled={blocked || now() < timer.from} onClick={() => resume(false)}>继续学习</button>}
          {session.mode === 'pomodoro' && !timer.running && <button className="ui-btn" disabled={blocked || now() < timer.from} onClick={() => resume(true)}>
            {restLeft < session.rest * 60 ? '继续休息 · ' + clockText(restLeft) : '休息 ' + session.rest + ' 分钟'}
          </button>}
          {lock && <button className="ui-btn" disabled={blocked} onClick={() => void leave(false, lock)}>保存并锁定</button>}
          {open && <button className="ui-btn" disabled={blocked} onClick={() => void leave(false, open)}>保存并打开练习</button>}
          <button className="ui-btn" disabled={blocked} onClick={() => void leave(false)}>保存并退出</button>
          <button className="ui-btn ui-btn-primary" disabled={blocked} onClick={() => void leave(true)}>完成任务</button>
        </div>
        <p className="text-xs text-muted">每分钟保存进度。换设备前请保存并退出，在今日计划核对停点版本。切到后台仅统计连续播放的课程，跳播或中断会暂停计时。完成任务只记录进度，评分在练习中提交。</p>
      </div>
    </Card>
  </div>
}
