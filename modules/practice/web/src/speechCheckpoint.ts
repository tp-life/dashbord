/** 续作文件由本人主动下载、重新选择。只包含媒体指纹、已校对文字和时间，禁止还原音频、模型、调用号与发送许可。 */
import type { Interval } from './mediaTimeline'
import { reviewedTrack, type SpeechLine } from './speechAudio'

const format = 'practice.speech.v1'

/** createCheckpoint 接收媒体指纹 string、已完成片段的截止毫秒 number 和校对行 SpeechLine[]。
 * 返回可下载 File，没有进度时返回空。仅导出白名单，避免把服务附加字段或本机路径带入文件。
 */
export function createCheckpoint(version: string, until: number, lines: SpeechLine[]): File | undefined {
  if (!lines.length) return
  const rows = lines.map(({ start_ms, end_ms, text }) => ({ start_ms, end_ms, text }))
  return new File([JSON.stringify({ format, version, until, rows })], 'practice-speech-' + until + '.json', { type: 'application/json' })
}

/** resumeCheckpoint 接收本人选择的 File、当前媒体指纹 string、许可范围 Interval 和撤销信号 AbortSignal。
 * 异步返回核对后的行与下一片段起点。文件错误、撤权、跨版本、超出选区或无剩余片段时抛错，不产生网络操作。
 */
export async function resumeCheckpoint(file: File, version: string, bounds: Interval, signal: AbortSignal) {
  // 字幕为 8 MiB 以内的有效文本，JSON 转义在极端情况下每个字节扩展到六个字符，另留逐行时间字段空间。
  if (file.size > 52 * 1024 * 1024) throw Error('续作文件过大，请重新选择。')
  const bytes = await file.arrayBuffer()
  signal.throwIfAborted()
  let saved
  try { saved = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes)) }
  catch { throw Error('无法解析续作文件。') }
  if (saved?.format !== format || saved.version !== version) throw Error('续作文件与本次音视频版本不匹配。')
  const until: number = saved.until
  if (!Number.isSafeInteger(until) || until <= bounds.start_ms || until + 250 > bounds.end_ms ||
    !Array.isArray(saved.rows) || !saved.rows.length || saved.rows.length > 50000) throw Error('请核对许可范围、进度和剩余时长。')
  const rows: SpeechLine[] = saved.rows.map((row: SpeechLine) => {
    if (typeof row?.text !== 'string') throw Error('续作字幕格式错误。')
    return { start_ms: row.start_ms, end_ms: row.end_ms, text: row.text }
  })
  // 沿用导出时的字幕校验，拒绝退序或越界内容。截止点按整段计算，避免末句之后的静音区被重复送审。
  if (!reviewedTrack(rows, { start_ms: bounds.start_ms, end_ms: until })) throw Error('续作字幕超出选区或时间轴无效。')
  return { rows, until }
}
