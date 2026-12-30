// 选段解码只读取用户刚选择的本机文件。临时采样、试听对象地址和字幕草稿不进入缓存、同步、备份或后台任务。
import { clockText, type Interval } from './mediaTimeline'

export type SpeechAudio = { samples: Uint8Array<ArrayBuffer>; digest: string; wave: Blob }
export type SpeechLine = Interval & { text: string }

/** speechAudio 接收原件、已核对的毫秒区间及取消信号，异步返回试听和确认共用的单声道采样。无声轨、格式不支持或中断时抛错。
 * 按媒体时间轴读取音频包，原始包可能横跨区间边界，必须在混音和重采样前裁切。中间静音保留空位，以免后续字幕提前。
 */
export async function speechAudio(file: File, clip: Interval, signal: AbortSignal): Promise<SpeechAudio> {
  const duration = clip.end_ms - clip.start_ms
  if (!Number.isSafeInteger(duration) || duration < 250 || duration > 120000) throw new Error('选区须在 0.25 到 120 秒之间')
  const { Input, BlobSource, AudioBufferSink, MP4, WEBM, MATROSKA, QTFF, WAVE, ADTS, MP3, FLAC, OGG } = await import('mediabunny')
  signal.throwIfAborted()
  // 只解析本地容器，不能沿播放列表或外链读取其他文件。离开页面立即释放文件源与解码器。
  const input = new Input({ source: new BlobSource(file), formats: [MP4, WEBM, MATROSKA, QTFF, WAVE, ADTS, MP3, FLAC, OGG] })
  /** dispose 无参数，停止解码并释放当前源，无业务返回值。重复清理安全。 */
  const dispose = () => input.dispose()
  signal.addEventListener('abort', dispose, { once: true })
  try {
    const track = await input.getPrimaryAudioTrack()
    if (!track || !(await track.canDecode())) throw new Error('没有能在本机解码的音轨，请改用本地字幕')
    const sink = new AudioBufferSink(track)
    const start = clip.start_ms / 1000
    const end = clip.end_ms / 1000
    let mono: AudioBuffer | undefined
    let copied = 0
    for await (const { buffer, timestamp } of sink.buffers(start, end)) {
      signal.throwIfAborted()
      const rate = buffer.sampleRate
      if (rate > 96000 || (mono && rate !== mono.sampleRate)) throw new Error('当前采样率不支持本机选段')
      mono ??= new AudioBuffer({ numberOfChannels: 1, length: Math.ceil(duration * rate / 1000), sampleRate: rate })
      const mixed = mono.getChannelData(0)
      // 向区间内侧取整。不同封装的首包可能早于零点，不能从首包开始直接拼接。
      const first = Math.max(0, Math.ceil((start - timestamp) * rate))
      const offset = Math.max(0, Math.round((timestamp - start) * rate) + first)
      const last = Math.min(buffer.length, Math.floor((end - timestamp) * rate), first + mixed.length - offset)
      if (last <= first) continue
      for (let channel = 0; channel < buffer.numberOfChannels; channel++) {
        const data = buffer.getChannelData(channel)
        for (let j = first; j < last; j++) mixed[offset + j - first] += data[j] / buffer.numberOfChannels
      }
      copied += last - first
    }
    if (!mono || !copied) throw new Error('所选范围没有可用音频')
    const renderer = new OfflineAudioContext(1, duration * 16, 16000)
    const source = renderer.createBufferSource()
    source.buffer = mono
    source.connect(renderer.destination)
    source.start()
    const data = (await renderer.startRendering()).getChannelData(0)
    return quantize(data, signal)
  } finally {
    signal.removeEventListener('abort', dispose)
    dispose()
  }
}

/** makeWave 接收量化后的十六位单声道采样，返回本机试听用 WAV，无网络操作。与服务端用同一固定格式，不携带原件的元数据。 */
function makeWave(samples: Uint8Array<ArrayBuffer>) {
  const header = new ArrayBuffer(44)
  const view = new DataView(header)
  const bytes = new Uint8Array(header)
  const encoder = new TextEncoder()
  bytes.set(encoder.encode('RIFF'), 0)
  bytes.set(encoder.encode('WAVEfmt '), 8)
  bytes.set(encoder.encode('data'), 36)
  view.setUint32(4, samples.byteLength + 36, true)
  view.setUint32(16, 16, true)
  view.setUint16(20, 1, true)
  view.setUint16(22, 1, true)
  view.setUint32(24, 16000, true)
  view.setUint32(28, 32000, true)
  view.setUint16(32, 2, true)
  view.setUint16(34, 16, true)
  view.setUint32(40, samples.byteLength, true)
  return new Blob([header, samples], { type: 'audio/wav' })
}

/** speechExcerpt 接收本轮 16 kHz 单声道 PCM 采样和毫秒区间，返回精确裁切的本机 WAV。
 * 无效区间不创建音频。每毫秒 16 个双字节采样，使用半开区间，避免原生播放器按进度事件停止时多播下一句。
 */
export function speechExcerpt(samples: SpeechAudio['samples'], { start_ms, end_ms }: Interval): Blob | undefined {
  if (!Number.isSafeInteger(start_ms) || !Number.isSafeInteger(end_ms) ||
      start_ms < 0 || start_ms >= end_ms || end_ms > samples.byteLength / 32) return
  return makeWave(samples.subarray(start_ms * 32, end_ms * 32))
}

/** encodeSpeech 接收已试听的音频采样，返回确认请求用的 Base64。分块转换防止大数组展开时调用栈溢出，无额外读盘。 */
export function encodeSpeech(samples: Uint8Array) {
  let binary = ''
  for (let i = 0; i < samples.length; i += 16384) binary += String.fromCharCode(...samples.subarray(i, i + 16384))
  return btoa(binary)
}

/** reviewedTrack 接收本人核对的字幕与许可范围，返回可重载的 VTT 文件。空行、时间倒序、缺失正文或越界返回空值，禁止导出错位轨道。 */
export function reviewedTrack(rows: SpeechLine[], clip: Interval): File | undefined {
  let previous = clip.start_ms
  let text = 'WEBVTT\n\n'
  for (const { start_ms, end_ms, text: body } of rows) {
    const line = body.trim()
    if (!Number.isSafeInteger(start_ms) || !Number.isSafeInteger(end_ms) || start_ms < previous || end_ms <= start_ms ||
      end_ms > clip.end_ms || !line || Array.from(line).length > 2000 || /\0|\r|\n[ \t]*\n|-->/.test(line)) return
    text += clockText(start_ms) + ' --> ' + clockText(end_ms) + '\n' + line + '\n\n'
    previous = start_ms
  }
  // 与重载入口采用相同的容量限制，不能导出本模块随后无法再次读取的累积字幕。
  if (!rows.length || rows.length > 50000) return
  const file = new File([text], 'captions-' + clip.start_ms + '-' + clip.end_ms + '.vtt', { type: 'text/vtt' })
  if (file.size <= 8 * 1024 * 1024) return file
}

/** recordingAudio 接收刚结束的浏览器录音与撤权信号，返回最多两分钟的试听采样。格式不支持或不足四分之一秒时拒绝，不写入历史。 */
export async function recordingAudio(recording: Blob, signal: AbortSignal): Promise<SpeechAudio> {
  signal.throwIfAborted()
  const decoder = new OfflineAudioContext(1, 1, 16000)
  const source = await decoder.decodeAudioData(await recording.arrayBuffer())
  signal.throwIfAborted()
  // 以解码后的时长为准，剔除容器尾部不足一毫秒的补齐数据。试听和传输严格共用同一份单声道采样。
  const length = Math.min(120000, Math.floor(source.length / 16)) * 16
  if (length < 4000) throw new Error('录音太短，请重新录制')
  const data = new Float32Array(length)
  for (let channel = 0; channel < source.numberOfChannels; channel++) {
    const values = source.getChannelData(channel)
    for (let i = 0; i < length; i++) data[i] += values[i] / source.numberOfChannels
  }
  return quantize(data, signal)
}

/** quantize 接收单声道浮点采样与取消信号，返回精确匹配的试听、上传字节和授权摘要。撤销或摘要不可用时不产生候选。 */
async function quantize(data: Float32Array, signal: AbortSignal): Promise<SpeechAudio> {
  signal.throwIfAborted()
  const samples = new Uint8Array(data.length * 2)
  const view = new DataView(samples.buffer)
  for (let i = 0; i < data.length; i++) view.setInt16(2 * i, Math.max(-32768, Math.min(32767, Math.round(data[i] * 32768))), true)
  const sum = await crypto.subtle.digest('SHA-256', samples)
  signal.throwIfAborted()
  const digest = Array.from(new Uint8Array(sum), b => b.toString(16).padStart(2, '0')).join('')
  return { samples, digest, wave: makeWave(samples) }
}
