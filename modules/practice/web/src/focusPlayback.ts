// 专注面板的媒体时钟。只观察面板中用户主动选择的原件。文件、媒体时钟及倍速不落盘，确认过的秒数沿用会话停点。
const selector = '[aria-label="专注音视频"] :is(audio,video)'

/** focusPlayer 接收当前专注根节点或空值，返回正在播放的课程节点。未就绪、暂停、拖动或失效时返回空，不接管其他播放器。 */
export function focusPlayer(root: HTMLElement | null) {
  const media = root?.querySelector<HTMLMediaElement>(selector)
  if (!media || !media.isConnected || media.closest('[hidden]') || media.paused || media.seeking || media.ended ||
    media.error || media.readyState < HTMLMediaElement.HAVE_CURRENT_DATA || media.playbackRate <= 0) return
  return media
}

/** backgroundPlayback 接收已开始播放的媒体、后台起始秒和中断回调，返回可释放的观察器。仅当前台本来就在计时才创建。
 * 播放器位置和单调时钟必须同时前进。快进不能挣得额外秒数，慢放按实际花费时间计，暂停、缓冲和跳播后必须回到前台手动继续。
 */
export function backgroundPlayback(media: HTMLMediaElement, start: number, stop: () => void) {
  const began = performance.now()
  const origin = media.currentTime
  const rate = media.playbackRate
  const controller = new AbortController()
  for (const event of ['pause', 'waiting', 'seeking', 'ended', 'ratechange', 'emptied', 'error']) {
    media.addEventListener(event, stop, { signal: controller.signal })
  }
  /** through 接收当前面板及服务器秒数，返回可信的播放截止秒。节点变化、时钟倒退或超过采样容差时返回空，停止后不补记。 */
  function through(root: HTMLElement | null, now: number) {
    if (focusPlayer(root) !== media || rate !== media.playbackRate) return
    const elapsed = (performance.now() - began) / 1000
    const played = (media.currentTime - origin) / rate
    // 允许浏览器短时间的解码与计时取整偏差。取两者较小者并向下取整，不能给未观察到的区间补时。
    if (!Number.isFinite(played) || played < 0 || Math.abs(played - elapsed) > 0.5) return
    return Math.min(now, start + Math.floor(Math.min(elapsed, played)))
  }
  /** release 无参数，撤销本次媒体监听，允许重复调用。返回前台后同一节点的暂停事件不得再中断普通阅读。 */
  function release() { controller.abort() }
  return { through, release }
}
