// 岗位面试与口语录音仅在当前轮次使用。本人另行选择才可在同一场复盘回放，文件、试听地址、草稿和许可均不持久化。
import { useEffect, useMemo, useRef, useState } from 'react'
import { voiceRhythm } from './voiceRhythm'
import { Notice } from './runtime'
import { SpeechRequest, useLocalURL } from './SpeechRequest'
import { recordingAudio, speechExcerpt, type SpeechAudio, type SpeechLine } from './speechAudio'

type Props = {
  session: string; turn: number; scope: string; allowed: () => boolean
  answer: string; write: (text: string) => void
  english?: boolean; retained?: boolean; retain?: (recording?: Blob) => void
}
type Capture = { controller: AbortController; stop?: () => void }

/** VoicePlayer 接收本机录音 Blob、无障碍名称 string 与可选采样 Uint8Array 和转写分段 SpeechLine[]，返回单轮播放器。回听失败保留手动定位。卸载时主动停播，即使地址已撤销，浏览器也可能继续播放已缓冲的声音。 */
function VoicePlayer({ recording, label, samples, lines }: {
  recording: Blob; label: string; samples?: SpeechAudio['samples']; lines?: SpeechLine[]
}) {
  const rhythm = useMemo(() => samples && voiceRhythm(samples), [samples])
  const [message, tell] = useState('')
  const player = useRef<HTMLAudioElement>(null)
  const [chosen, select] = useState<number>()
  const [rate, setRate] = useState(1)
  useEffect(() => { select(undefined) }, [lines])
  // 只保留一份切片。识别稿被丢弃或换轮时不能按旧时间戳继续播放另一份录音。
  const active = chosen === undefined ? undefined : lines?.[chosen]
  const excerpt = useMemo(() => samples && active ? speechExcerpt(samples, active) : undefined, [samples, active])
  const url = useLocalURL(active ? excerpt : recording)
  useEffect(() => {
    const current = player.current
    if (!current || !url) return
    // 地址随文件更换。只在本次绑定存续期间允许读取音频，撤销后让浏览器放弃已解码的缓存。
    current.src = url
    /** pause 无参数，隐藏或开始其他采集时停止私密回听，不在回到前台后自动恢复。无返回值及外部请求。 */
    function pause() { current?.pause() }
    /** hidden 无参数，仅切入后台时暂停，避免前台恢复中断用户手动播放。无返回值。 */
    function hidden() { if (document.hidden) pause() }
    window.addEventListener('pagehide', pause)
    window.addEventListener('practice:voice-input', pause)
    document.addEventListener('visibilitychange', hidden)
    return () => {
      window.removeEventListener('pagehide', pause)
      window.removeEventListener('practice:voice-input', pause)
      document.removeEventListener('visibilitychange', hidden)
      current.pause()
      current.removeAttribute('src')
      current.load()
    }
  }, [url])
  // 播放速度只作用于本机播放器。切段时浏览器会把速度重置，因此每次绑定新地址都恢复用户选择。
  useEffect(() => {
    const current = player.current
    if (!current || !url) return
    current.defaultPlaybackRate = current.playbackRate = rate
  }, [url, rate])
  /** choose 接收本轮的识别区间序号 index（number，省略则返回整轮），切换前先停播，无返回值。手动启动播放以兼容移动浏览器。 */
  function choose(index?: number) {
    player.current?.pause()
    tell('')
    select(index)
  }
  /** replay 接收停顿起点秒数 number，返回 Promise<void>。提前一秒播放便于听清前后连读，浏览器拒绝时保留原生控件。 */
  async function replay(start: number) {
    const audio = player.current
    if (!audio || !url) return
    tell('')
    try {
      audio.currentTime = Math.max(0, start - 1)
      await audio.play()
    } catch {
      if (player.current === audio) tell('请在播放器中手动定位后回听。')
    }
  }
  return <>
    <audio ref={player} className="w-full" controls preload="metadata" controlsList="nodownload" aria-label={label} />
    {samples && <label className="flex items-center gap-2 text-xs">回听速度
      <select aria-label="回听速度" className="ui-select w-auto" value={rate} onChange={e => setRate(Number(e.target.value))}>
        {[0.65, 0.8, 1].map(n => <option value={n} key={n}>{n} 倍速</option>)}
      </select>
    </label>}
    {lines && lines.length > 0 && <section className="space-y-2 text-sm" aria-label="分段核听">
      <p className="text-xs text-muted">按识别服务返回的时间选段，用上方播放器重复核听。分段文字为原始识别结果，校对不会改变时间。</p>
      <div className="flex max-h-48 flex-col gap-1 overflow-auto">
        <button type="button" className="ui-btn min-h-11" aria-pressed={!active} onClick={() => choose()}>完整录音</button>
        {/* 同一时刻可能有多条重叠字幕，本轮原稿不排序，用序号区分相同起点。 */}
        {lines.map((line, i) => <button type="button" key={i} aria-pressed={line === active}
          className={'min-h-11 break-words rounded-lg border p-2 text-left ' + (line === active ? 'border-primary bg-primary-soft' : 'border-hairline')}
          onClick={() => choose(i)}>
          <span className="block text-xs text-muted">第 {i + 1} 段 · {(line.start_ms / 1000).toFixed(2)} – {(line.end_ms / 1000).toFixed(2)} 秒</span>
          {line.text}
        </button>)}
      </div>
      {active && <p role="status">{excerpt ? '已选第 ' + (lines.indexOf(active) + 1) + ' 段，可播放核对。' : '分段时间无效，请选择完整录音。'}</p>}
    </section>}
    {rhythm && !active && <details className="rounded-lg border border-hairline p-3 text-xs">
      <summary className="cursor-pointer font-medium">本机节奏回听 · {rhythm.quiet ? '请检查音量' : rhythm.pauses.length + ' 处可能的停顿'}</summary>
      <div className="my-2 flex h-12 items-center gap-px" aria-hidden="true">
        {rhythm.bars.map((v,i) => <span key={i} className="min-w-0 flex-1 rounded bg-primary" style={{height: Math.max(3, v * 100) + '%'}} />)}
      </div>
      {rhythm.quiet && <p>检测到的声音很弱，试试靠近麦克风后重新录制。</p>}
      {rhythm.saturated && <p>有较多接近满幅的采样，回听是否失真，可尝试降低麦克风增益。</p>}
      <p>按音量估计句中至少 0.4 秒的间隔。背景噪声也会影响结果。点击时间从前一秒回听，核对意群、连读和换气。结果不计分。</p>
      <div className="mt-2 flex max-h-32 flex-wrap gap-1 overflow-auto">
        {rhythm.pauses.map(p => <button className="ui-btn ui-btn-sm" key={p.start} onClick={() => replay(p.start)}>
          {p.start.toFixed(2)} 秒 · 停 {(p.end - p.start).toFixed(2)} 秒</button>)}
      </div>
      {message && <p role="status">{message}</p>}
    </details>}
  </>
}

/** JobPlayback 接收曾明确许可的录音、轮次与清除回调，返回仅限本场使用的回放控件。撤销时卸载并释放对象地址，无上传操作。 */
export function JobPlayback({ recording, turn, discard }: { recording: Blob; turn: number; discard: () => void }) {
  return <div className="min-w-0 space-y-1">
    <VoicePlayer recording={recording} label={'回放第 ' + turn + ' 轮录音'} />
    <button className="ui-btn ui-btn-sm" onClick={discard}>清除第 {turn} 轮录音</button>
  </div>
}

/** JobVoice 接收本场标识、当前轮次、工作区、计时校验和文字及回放授权操作，返回本轮录音控件。
 * 授权弹窗可能在换题后才返回。每次申请独立持有取消信号，只有当前轮仍有效时才能开始采集或采用识别结果。
 */
export function JobVoice({ session, turn, scope, allowed, answer, write, retained, retain, english }: Props) {
  const capture = useRef<Capture | null>(null)
  const [state, change] = useState<'idle' | 'asking' | 'recording' | 'processing'>('idle')
  const [elapsed, tick] = useState(0)
  const [audio, listen] = useState<SpeechAudio>()
  const [draft, edit] = useState<string>()
  const [lines, segment] = useState<SpeechLine[]>()
  const [error, warn] = useState('')
  const supported = typeof MediaRecorder !== 'undefined' && !!navigator.mediaDevices?.getUserMedia && !!window.isSecureContext
  const combined = [answer.trimEnd(), draft?.trim()].filter(Boolean).join('\n')

  /** abort 无参数，丢弃未结束的采集和解码，无返回值。信号处理器先停麦再丢弃音频块，许可请求晚到也不会继续录音。 */
  function abort() {
    capture.current?.controller.abort()
    capture.current = null
    change('idle')
  }

  useEffect(() => {
    /** hidden 无参数，切至后台或离开页面时中断采集，不自动恢复。当前已填写的文字继续留在原轮。 */
    function hidden() {
      if (!capture.current) return
      abort()
      warn('已停止麦克风并丢弃未完成的录音，仍可继续文字作答。')
    }
    /** visibility 无参数，只有页面被隐藏时才撤权，避免前台恢复触发重复停止。 */
    function visibility() { if (document.hidden) hidden() }
    document.addEventListener('visibilitychange', visibility)
    window.addEventListener('pagehide', hidden)
    return () => {
      document.removeEventListener('visibilitychange', visibility)
      window.removeEventListener('pagehide', hidden)
      capture.current?.controller.abort()
      capture.current = null
    }
  }, [])

  /** begin 无参数，异步请求本轮麦克风并最多录制两分钟，无业务返回值。拒绝、设备移除、超时或编码失败均释放音轨，保留手写答案。 */
  async function begin() {
    if (capture.current || audio || !allowed() || document.hidden) return
    const op: Capture = { controller: new AbortController() }
    const { signal } = op.controller
    capture.current = op
    // 避免把正在朗读的目标句录进用户的跟读。仅停止学习页本次播放，不干涉其他页面。
    window.dispatchEvent(new Event('practice:voice-input'))
    change('asking'); warn(''); tick(0)
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true, video: false })
      /** release 无参数，终止刚申请的所有轨道，无返回值。即使用户已离开这一轮，也要释放迟到的设备授权。 */
      function release() { for (const track of stream.getTracks()) track.stop() }
      if (signal.aborted || document.hidden || !allowed()) {
        release()
        // 先前取消的申请可能在新一轮申请之后才获批，不能让旧回调取消当前录音。
        if (capture.current === op) abort()
        return
      }
      signal.addEventListener('abort', release, { once: true })
      const recorder = new MediaRecorder(stream)
      const chunks: Blob[] = []
      const started = performance.now()
      let timer: number | undefined
      let requested = false
      /** stop 无参数，主动结束当前录音，无返回值。先标记预期结束，再停麦，不把系统撤权当作可试听的完整回答。 */
      function stop() {
        if (signal.aborted || requested) return
        requested = true
        window.clearInterval(timer)
        change('processing')
        if (recorder.state !== 'inactive') recorder.stop()
        release()
      }
      /** failed 无参数，取消中断的录音并向用户提示；来自旧轮的事件直接丢弃。 */
      function failed() {
        if (signal.aborted) return
        abort()
        warn('录音中断、时间过短或格式不可用。可以重录或继续手写，已有回答未改动。')
      }
      op.stop = stop
      signal.addEventListener('abort', () => {
        window.clearInterval(timer)
        chunks.length = 0
        if (recorder.state !== 'inactive') recorder.stop()
      }, { once: true })
      // 部分设备撤销权限时先静音再结束音轨。中断后不保留半段录音，也不能在设备恢复时自行继续。
      for (const track of stream.getAudioTracks()) {
        track.onended = failed
        track.onmute = () => { if (!requested) failed() }
      }
      recorder.onerror = failed
      recorder.ondataavailable = event => {
        if (!signal.aborted && event.data.size) chunks.push(event.data)
      }
      // 只有手动停止或达到录音上限才解码。浏览器产生最后一个数据块晚于 stop 调用，必须等待停止事件。
      recorder.onstop = async () => {
        if (signal.aborted) return
        if (!requested || !chunks.length) { failed(); return }
        try {
          const next = await recordingAudio(new Blob(chunks, { type: recorder.mimeType }), signal)
          if (signal.aborted || capture.current !== op) return
          // 解码可能晚于考试截止或页面切换。停麦后不能再靠计时器清理状态，失去许可就主动结束本轮。
          if (document.hidden || !allowed()) { abort(); return }
          op.controller.abort()
          capture.current = null
          listen(next); change('idle')
        } catch { failed() }
      }
      recorder.start()
      change('recording')
      // 浏览器可能合并定时器。以单调时钟核对上限，严格计时已到时由父级立即结束当前轮次。
      timer = window.setInterval(() => {
        if (!allowed()) { abort(); return }
        const seconds = Math.floor((performance.now() - started) / 1000)
        tick(seconds)
        if (seconds >= 120) stop()
      }, 200)
    } catch {
      if (!signal.aborted) {
        abort()
        warn('无法开启麦克风。请核对设备和浏览器权限，或直接输入回答。')
      }
    }
  }

  /** clear 无参数，撤销当前录音与转写草稿及其在本场的回放许可，无返回值。已经采用的文字由本人编辑或删除。 */
  function clear() {
    abort()
    retain?.(undefined); listen(undefined); edit(undefined); segment(undefined); warn('')
  }
  return <section className="min-w-0 space-y-2 rounded-lg border border-hairline p-3" aria-label="本轮语音作答">
    {error && <Notice tone="warn">{error}</Notice>}
    {!supported ? <p>当前页面不支持录音，请使用文字作答。录音需要安全连接和浏览器麦克风权限。</p> :
      audio ? <>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <strong>本轮试听 · {(audio.samples.length / 32000).toFixed(1)} 秒</strong>
          <button className="ui-btn ui-btn-sm" onClick={clear}>清除录音与转写草稿</button>
        </div>
        <VoicePlayer recording={audio.wave} samples={audio.samples} lines={lines} label="试听本轮录音" />
        {retain && <label className="flex items-start gap-2"><input type="checkbox" checked={retained} aria-label="本场允许回放本轮录音"
          onChange={e => retain(e.target.checked ? audio.wave : undefined)} />本场复盘可回放，保存或退出即清除</label>}
        <p className="text-xs text-muted">{retained ? '可只录音并提交。未填写文字时，历史仅记本轮为语音练习。' : '换题或结束后清除录音。可边听边手写，也可单独授权转写。'}</p>
        {draft !== undefined ? <>
          <label className="block">校对本轮转写
            <textarea aria-label={english ? "校对英语转写" : "校对面试转写"} className="ui-textarea w-full" autoComplete="off" spellCheck={false} rows={4}
              value={draft} onChange={e => edit(e.target.value)} />
          </label>
          <p className="text-xs text-muted">校对后追加到回答末尾，可继续修改。只有采用的文字随本人确认保存的复盘进入历史。</p>
          {combined.length > 4000 && <Notice tone="warn">追加后超过 4000 字，请先删减。</Notice>}
          <div className="flex flex-wrap gap-2">
            <button className="ui-btn" onClick={() => { edit(undefined); segment(undefined) }}>丢弃转写</button>
            <button className="ui-btn ui-btn-primary" disabled={!draft.trim() || combined.length > 4000}
              onClick={() => { if (allowed()) { write(combined); edit(undefined); segment(undefined) } }}>采用校对文字</button>
          </div>
        </> : <SpeechRequest scope={scope} audio={audio} job={{ session, turn, english }} allowed={allowed}
          review={rows => { segment(rows); edit(rows.map(row => row.text).join('\n')) }} />}
      </> : state === 'idle' ? <div className="flex flex-wrap items-center gap-2">
        <button className="ui-btn ui-btn-sm" onClick={begin}>开始本轮录音</button>
        <span className="text-xs text-muted">可选 · 最长 2 分钟 · 默认仅本轮试听 · 转写另行授权</span>
      </div> : <div className="flex flex-wrap items-center gap-2">
        <span role="status">{state === 'asking' ? '等待麦克风授权…' : state === 'recording' ? '正在录音 · ' + elapsed + ' / 120 秒' : '正在本机准备试听…'}</span>
        {state === 'recording' && <button className="ui-btn ui-btn-primary" onClick={() => capture.current?.stop?.()}>停止并试听</button>}
        <button className="ui-btn" onClick={abort}>取消录音</button>
      </div>}
  </section>
}
