/** AI 设置页通过宿主公开语音接口试听，不需要载入阅读器或依赖其播放状态。 */
import { claimMediaPlayback } from '@workbench/shell'

let playing: HTMLAudioElement | undefined
let request: AbortController | undefined

/** 停止试听并撤销临时音频地址，无参数、返回值或异常。重复停止时保持幂等。 */
function stop() {
  request?.abort()
  request = undefined
  if (playing) {
    playing.pause()
    URL.revokeObjectURL(playing.src)
    playing = undefined
  }
}

/** 试听字符串 text，onStart 为播放后可选回调。返回播放结束的异步信号，合成和播放失败交给设置页显示。 */
async function play(text: string, onStart?: () => void) {
  stop()
  const current = new AbortController()
  request = current
  try {
    const response = await fetch('/api/ai/speech', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ text }), signal: current.signal,
    })
    if (!response.ok) throw new Error((await response.json().catch(() => ({}))).error || `HTTP ${response.status}`)
    const blob = await response.blob()
    if (current.signal.aborted) return
    const audio = new Audio(URL.createObjectURL(blob))
    playing = audio
    claimMediaPlayback('listen')
    await audio.play()
    if (current.signal.aborted) return
    onStart?.()
    await new Promise<void>((resolve, reject) => {
      audio.onended = audio.onpause = () => resolve()
      audio.onerror = () => reject(new Error('试听播放失败'))
      current.signal.addEventListener('abort', () => resolve(), { once: true })
    })
  } catch (error) {
    if (!current.signal.aborted) throw error
  } finally {
    if (request === current) stop()
  }
}

export const previewVoice = { play, stop }
