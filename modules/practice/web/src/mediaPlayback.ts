// 当前播放器的时轴控制。一次只允许一个活动播放区间，所有计时与倍速只属于本机当前弹窗，不产生评分、出站意图或播放事件流水。
import { useEffect, useRef, useState } from 'react'
import type { MediaChapter } from './mediaChapters'
import type { Interval } from './mediaTimeline'

type WindowState = Interval & { repeat: boolean; chapterRun: boolean }

/** useMediaPlayback 接收错误提示回调和可选的课程章节，返回播放器引用、可见进度、原件范围和播放命令。解码或播放被浏览器拒绝时保留手动操作。 */
export function useMediaPlayback(warn: (message: string) => void, chapters?: MediaChapter[]) {
  const player = useRef<HTMLMediaElement | null>(null)
  const bounds = useRef<Interval | undefined>(undefined)
  const playing = useRef<WindowState | undefined>(undefined)
  const [limit, setLimit] = useState<Interval>()
  const [loop, setLoop] = useState(false)
  const [ms, setMS] = useState(0)
  const [speed, setSpeed] = useState(1)
  // 以一次到达事件标识一次连续播放。暂停、拖动、重新渲染与同步刷新均不能补发上次的事件。
  const [arrival, arrive] = useState<{ at: number }>()
  const [finished, finish] = useState<MediaChapter>()
  const outline = useRef(chapters)
  const lastAt = useRef(0)
  const frame = useRef<number>(0)
  const previous = useRef(0)

  /** stopFrame 无参数，释放当前帧任务，无返回值。暂停、卸载和重复播放时都要清理，避免多个计时器互相跳转。 */
  function stopFrame() { cancelAnimationFrame(frame.current); frame.current = 0 }

  // 逐帧检查需要看到同步后的目录。只有实际内容变更时才解除旧区间，避免其他设备改标签或写笔记打断播放。
  useEffect(() => {
    if (JSON.stringify(outline.current) === JSON.stringify(chapters)) return
    outline.current = chapters
    finish(undefined)
    cancelSegment()
    lastAt.current = Math.round((player.current?.currentTime ?? 0) * 1000)
  }, [chapters])

  /** reset 无参数，停止播放和区间计时并清空时轴，无返回值。授权失效后即使旧媒体节点仍有事件，也没有可继续播放的范围。 */
  function reset() {
    stopFrame()
    bounds.current = undefined
    playing.current = undefined
    player.current?.pause()
    lastAt.current = 0; finish(undefined); arrive(undefined)
    setLimit(undefined); setLoop(false); setMS(0)
  }

  /** setup 接收登记的时间范围与可选停点毫秒，返回是否成功定位。原件太短时拒绝播放，避免把越界片段截到最后一句。 */
  function setup(range: Interval, at?: number) {
    const el = player.current
    if (!el) return false
    const duration = Math.round(el.duration * 1000)
    const end = range.end_ms || duration
    const start = range.start_ms
    if (!Number.isSafeInteger(duration) || end > duration || end <= start || (at !== undefined && (at < start || at > end))) return false
    const window = { start_ms: start, end_ms: end }
    bounds.current = window
    setLimit(window)
    el.playbackRate = speed
    el.currentTime = (at ?? start) / 1000
    lastAt.current = at ?? start
    setMS(at ?? start)
    return true
  }

  /** play 接收已授权的媒体节点，异步启动，忽略切换片段或关闭引发的中断，其余错误提示用户手动播放。 */
  function play(el: HTMLMediaElement) {
    void el.play().catch(error => {
      if (player.current === el && error?.name !== 'AbortError') warn('无法播放，请检查文件格式或手动点击播放')
    })
  }

  /** seek 接收绝对毫秒、可选单次片段、循环开关及是否按章学习，返回是否接受操作。传入片段立即播放，否则只定位并取消原循环。 */
  function seek(at: number, segment?: Interval, repeat = false, chapterRun = false) {
    const el = player.current
    const range = bounds.current
    if (!el || !range || at < range.start_ms || at > range.end_ms || (segment &&
      (segment.start_ms !== at || segment.end_ms <= at || segment.end_ms > range.end_ms))) return false
    lastAt.current = at; finish(undefined)
    playing.current = segment ? { ...segment, repeat, chapterRun } : undefined
    setLoop(!!segment && repeat)
    el.currentTime = at / 1000
    setMS(at)
    if (segment) play(el)
    return true
  }

  /** cancelSegment 无参数，解除片段边界并继续受原资料区间约束。跳播到其他位置后不复用前一句循环，无返回或异常。 */
  function cancelSegment() { playing.current = undefined; setLoop(false) }

  /** sample 无参数，同步实际播放时间，越界时回到片段开头或停在末尾。原生拖动、时间事件与动画帧调用相同规则，无持久化副作用。
   * 浏览器后台会暂停动画帧，保留原生时间更新及结束事件兜底。循环在原件末尾也需重启已自然停止的媒体。
   */
  function sample() {
    const el = player.current
    if (!el || !bounds.current) return
    let t = Math.round(el.currentTime * 1000)
    // 原生进度条和媒体快捷键可能先于定位事件触发播放帧。拖出一句或一章就释放该临时区间，
    // 避免帧回调反复重设时间而无法完成解码。卡片的原始回放边界独立保存在资料范围中，仍然生效。
    const segment = playing.current
    if (el.seeking && segment && (t < segment.start_ms || t >= segment.end_ms)) cancelSegment()
    const window = playing.current ?? bounds.current
    // 只在连续播放越过边界时提示。原生拖动会先触发定位事件，字幕练习、任意区间与循环也不构成章节学习结束。
    const before = lastAt.current
    const advancing = !el.seeking && (!el.paused || el.ended) && t > before
    const completed = advancing &&
      (!playing.current || playing.current.chapterRun && !playing.current.repeat) &&
      outline.current?.find(c => before < c.end_ms && t >= c.end_ms && c.end_ms <= window.end_ms)
    if (completed) {
      el.pause()
      cancelSegment()
      t = completed.end_ms
      if (Math.round(el.currentTime * 1000) !== t) el.currentTime = t / 1000
      finish(completed)
      arrive({ at: t })
    } else if (t < window.start_ms || (playing.current?.repeat && (t >= window.end_ms || el.ended))) {
      const resume = el.ended && playing.current?.repeat
      t = window.start_ms
      el.currentTime = t / 1000
      if (resume) play(el)
    } else if (t >= window.end_ms) {
      // 末章未覆盖片尾或课程尚无目录时，正常播到登记终点也可记录进度。手选片段即使恰好结束于片尾也排除。
      if (advancing && !playing.current && before < window.end_ms) arrive({ at: window.end_ms })
      el.pause()
      if (t > window.end_ms) el.currentTime = window.end_ms / 1000
      t = window.end_ms
      cancelSegment()
    }
    lastAt.current = t
    // 边界每帧判断，界面只每 80 毫秒刷新一次。停下和定位时立即同步显示的时间。
    const now = performance.now()
    if (el.paused || el.seeking || now - previous.current >= 80) {
      previous.current = now
      setMS(t)
    }
  }

  /** seeking 无参数，重置连续播放的比较起点，返回空。播放器自行校准到章末不隐藏刚出现的提示。 */
  function seeking() {
    const t = Math.round((player.current?.currentTime ?? 0) * 1000)
    lastAt.current = t
    if (finished && finished.end_ms !== t) finish(undefined)
    sample()
  }

  /** start 无参数，开始前台逐帧检查，无返回值。就绪前禁止播放，重复播放事件不会叠加帧任务。 */
  function start() {
    if (!bounds.current) { player.current?.pause(); return }
    finish(undefined)
    stopFrame()
    /** tick 无参数，按当前时轴处理边界，播放期间预约下一帧，媒体节点离开时自然结束。 */
    function tick() {
      sample()
      if (player.current && !player.current.paused) frame.current = requestAnimationFrame(tick)
    }
    tick()
  }

  /** rate 接收下拉选项倍速，更新当前播放器，无返回值。兼容不支持特定倍速的浏览器，失败时保持原速。 */
  function rate(value: number) {
    try {
      if (player.current) player.current.playbackRate = value
      setSpeed(value)
    } catch { warn('当前浏览器不支持此倍速') }
  }

  useEffect(() => stopFrame, [])
  return { player, limit, ms, speed, loop, finished, arrival, reset, setup, seek, cancelSegment, rate,
    events: { onPlay: start, onPause: stopFrame, onTimeUpdate: sample, onSeeking: seeking, onEnded: sample } }
}
