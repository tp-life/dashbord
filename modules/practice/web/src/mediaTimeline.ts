// 资料播放时间轴。所有定位使用整数毫秒，文件只在当前浏览器读取，服务器只接收用户确认的位置和内容版本。
export type PlaybackPoint = { version: string; at_ms: number; note?: string }
export type Interval = { start_ms: number; end_ms: number }
export type MediaClip = Interval & { version: string; chapter?: string; track?: string; cue?: number }
export type Cue = Interval & { text: string; number: number }
export type SubtitleTrack = { version: string; cues: Cue[] }

/** clockText 接收毫秒数，返回可用于控件和出处的绝对时间。未加载时按零显示，不会因小时数超过两位截断。 */
export function clockText(value: number) {
  const ms = Number.isFinite(value) ? Math.max(0, Math.round(value)) : 0
  const sec = Math.floor(ms / 1000)
  const parts = [Math.floor(sec / 3600), Math.floor(sec / 60) % 60, sec % 60]
  return parts.map(n => String(n).padStart(2, '0')).join(':') + '.' + String(ms % 1000).padStart(3, '0')
}

/** intervalText 接收一个片段，返回不包含路径或选文的时间范围说明，无异常。 */
export function intervalText(clip: Interval) {
  return clockText(clip.start_ms) + ' – ' + clockText(clip.end_ms)
}

/** fileVersion 接收用户选择的本地文件、取消信号和可选进度通知，异步返回内容指纹。读取失败或授权取消会拒绝任务。
 * 每次最多读取 4 MiB，按固定顺序拼接每块的 SHA-256，再用 SHA-256 汇总。避免一次把长课程载入内存。
 * 文件名、修改日期和机器路径不影响跨端匹配。取消后不再读取下一块，迟到的摘要不得交给已切换的页面。
 */
export async function fileVersion(file: File, signal: AbortSignal, progress?: (percent: number) => void) {
  if (!file.size) throw new Error('文件是空的，请重新选择')
  if (!crypto.subtle) throw new Error('请使用本机或 HTTPS 页面核对文件版本')
  const stride = 4 * 1024 * 1024
  const count = Math.ceil(file.size / stride)
  const blocks = new Uint8Array(32 * count)
  for (let i = 0; i < count; i++) {
    signal.throwIfAborted()
    const bytes = await file.slice(i * stride, (i + 1) * stride).arrayBuffer()
    const hash = await crypto.subtle.digest('SHA-256', bytes)
    signal.throwIfAborted()
    blocks.set(new Uint8Array(hash), i * 32)
    progress?.(Math.floor((i + 1) * 100 / count))
  }
  const bytes = await crypto.subtle.digest('SHA-256', blocks)
  signal.throwIfAborted()
  return Array.from(new Uint8Array(bytes), b => b.toString(16).padStart(2, '0')).join('')
}

/** cueTime 接收字幕起止时间及段号，返回绝对毫秒。接受两种小数分隔符与省略小时的格式，非法分秒直接报告所在段。 */
function cueTime(text: string, index: number) {
  const match = /^(?:(\d{1,6}):)?([0-5]?\d):([0-5]\d)[.,](\d{1,3})$/.exec(text)
  if (!match) throw new Error('第 ' + index + ' 段字幕的时间格式有误')
  return ((Number(match[1] || 0) * 60 + Number(match[2])) * 60 + Number(match[3])) * 1000 + Number(match[4].padEnd(3, '0'))
}

/** parseCues 接收 UTF-8 解码的 SRT 或 WebVTT 文本，返回按时间排序的非空字幕，保留原文件中的顺序编号。
 * 拒绝损坏的时间、空段及超量输入，避免跳过坏段使后面所有引用错位。正文通过纯文本渲染，不执行字幕附带的样式和标签。
 */
export function parseCues(raw: string): Cue[] {
  const cues: Cue[] = []
  const sections = raw.replace(/^\uFEFF/, '').replace(/\r\n?/g, '\n').trim().split(/\n[ \t]*\n+/)
  for (const block of sections) {
    const lines = block.trim().split('\n')
    if (/^(WEBVTT|NOTE|STYLE|REGION)(?:\s|$)/.test(lines[0]) && !lines[0].includes('-->')) continue
    const n = cues.length + 1
    if (n > 50000) throw new Error('单轨最多支持 5 万段，请分章载入')
    // 两种格式都允许单独的标识行，定位使用段序号和轨道摘要，不信任文件自带的重复标识。
    const row = lines[0].includes('-->') ? 0 : 1
    const times = /^(\S+)\s+-->\s+(\S+)(?:\s+.*)?$/.exec(lines[row]?.trim() ?? '')
    if (!times) throw new Error('第 ' + n + ' 段缺少时间轴，请使用 UTF-8 的 SRT 或 VTT 字幕')
    const start_ms = cueTime(times[1], n)
    const end_ms = cueTime(times[2], n)
    const text = lines.slice(row + 1).join('\n').trim()
    if (end_ms <= start_ms || !text || text.includes('-->') || text.length > 16000) throw new Error('请核对第 ' + n + ' 段的选文、分段和起止时间')
    cues.push({ number: n, start_ms, end_ms, text })
  }
  if (!cues.length) throw new Error('没有可用的字幕段')
  return cues.sort((a, b) => a.start_ms - b.start_ms || a.number - b.number)
}

/** loadTrack 接收本地字幕和取消信号，返回可回查的完整轨道。拒绝过大的文件、错误编码和已丢失的读取权限。 */
export async function loadTrack(file: File, signal: AbortSignal): Promise<SubtitleTrack> {
  if (file.size > 8 * 1024 * 1024) throw new Error('单轨字幕最多 8 MiB，请分章载入')
  const version = await fileVersion(file, signal)
  const bytes = await file.arrayBuffer()
  signal.throwIfAborted()
  return { version, cues: parseCues(new TextDecoder('utf-8', { fatal: true }).decode(bytes)) }
}

/** timeline 接收按开始时间排序的段落，返回按毫秒取当前句的函数。空白区间返回空值，不沿用上一句。
 * 二分找到最后一个已开始的段，重叠时向前回溯到最近仍有效的段；前缀最晚结束时间避免在长静音处遍历整轨。
 */
export function timeline(cues: Cue[]) {
  const until: number[] = []
  for (const cue of cues) until.push(Math.max(until.at(-1) || 0, cue.end_ms))
  /** at 接收绝对毫秒，返回当前句或空值。左闭右开，连续两句交界时选择下一句。 */
  return function at(ms: number): Cue | undefined {
    let left = 0
    let right = cues.length
    while (left < right) {
      const mid = Math.floor((left + right) / 2)
      if (cues[mid].start_ms <= ms) left = mid + 1
      else right = mid
    }
    for (let i = left - 1; i >= 0 && until[i] > ms; i--) if (cues[i].end_ms > ms) return cues[i]
  }
}
