// 学习目录的本机识别器。自动候选与手写条目都须逐项展示后由本人确认，文件、字幕轨道和未保存内容不离开当前页面。
import type { Cue, Interval, MediaClip } from './mediaTimeline'

export type MediaChapter = Interval & { id: string; title: string }
export type MediaOutline = { version: string; chapters: MediaChapter[] }
type Marker = { start_ms: number; title: string; end_ms?: number }

/** chapterClip 接收已核对的章节和文件版本，返回只携带编号、时间与版本的播放选区，不向制卡或题库复制整个目录。 */
export function chapterClip(row: MediaChapter, version: string): MediaClip {
  return { version, chapter: row.id, start_ms: row.start_ms, end_ms: row.end_ms }
}

/** withChapter 接收手选区间或字幕句、当前目录，返回精确落在单章中的引用。跨章或版本不符时只保留时间，不猜测归属。 */
export function withChapter(clip: MediaClip, outline?: MediaOutline): MediaClip {
  const row = outline?.version === clip.version && outline.chapters.find(c => c.start_ms <= clip.start_ms && c.end_ms >= clip.end_ms)
  return { ...clip, chapter: row ? row.id : undefined }
}

/** outlineError 接收按时间升序的候选章节和授权区间，返回首处错误提示。允许间隔，不自动裁剪、拼接或挪动本人输入的边界。 */
export function outlineError(rows: MediaChapter[], bounds: Interval) {
  if (rows.length > 200) return '一份资料最多保存 200 章，请缩小登记范围。'
  const seen = new Set<string>()
  let last = bounds.start_ms
  for (const [i, row] of rows.entries()) {
    const label = '第 ' + (i + 1) + ' 章'
    // 两条从同一时刻识别出的记录共享稳定编号，不能仅靠移动时间把它们变成两个独立章节。
    if (seen.has(row.id)) return label + '与其他章节编号重复，请移除后手动添加。'
    seen.add(row.id)
    if (!row.title.trim() || Array.from(row.title.trim()).length > 120 || /[\0\r\n]/.test(row.title)) return label + '标题应为单行 1 至 120 字。'
    if (!Number.isSafeInteger(row.start_ms) || !Number.isSafeInteger(row.end_ms) || row.start_ms < bounds.start_ms ||
        row.end_ms > bounds.end_ms || row.end_ms <= row.start_ms) return label + '的时间应位于课程范围，且终点晚于起点。'
    if (row.start_ms < last) return label + '与上一章重叠，请校正时间。'
    last = row.end_ms
  }
  return ''
}

/** candidates 接收按时间排列的标记、授权范围，返回可核对的目录。无终点的标记以后一章的起点或原件末尾收束。
 * 只接受完全位于授权范围内的候选。相同原件相同起点用相同编号，避免两端独立识别后重复新增，后续手动校时保留该编号。
 */
function candidates(markers: Marker[], bounds: Interval): MediaChapter[] {
  const rows: MediaChapter[] = []
  for (const [i, m] of markers.entries()) {
    const end = m.end_ms ?? markers[i + 1]?.start_ms ?? bounds.end_ms
    if (m.start_ms < bounds.start_ms || m.start_ms >= bounds.end_ms || end > bounds.end_ms) continue
    if (rows.length >= 200) throw new Error('候选超过 200 章，请缩小范围，或选择仅含章节的文件。')
    rows.push({ id: 'chapter-' + m.start_ms, title: m.title.trim(), start_ms: m.start_ms, end_ms: end })
  }
  if (!rows.length) throw new Error('当前范围内没有识别到章节，可导入章节轨或手动添加。')
  return rows
}

/** cueChapters 接收原文字幕或专门选择的章节轨、可用区间和是否为专用轨。返回候选，未匹配时抛出可读提示。
 * 原文轨只识别显式章节标题，不把每行对白或大段静音推断为新章。专用章节轨尊重每条已有的起止时间。
 */
export function cueChapters(cues: Cue[], bounds: Interval, dedicated: boolean) {
  const markers: Marker[] = []
  for (const cue of cues) {
    const title = cue.text.split('\n')[0].trim()
    if (dedicated || /^(?:第\s*[〇零一二三四五六七八九十百千两\d]+\s*[章节讲课篇部]|(?:chapter|lesson|part|unit)\s+(?:\d+|[ivxlcdm]+)\b)/i.test(title)) {
      markers.push({ title, start_ms: cue.start_ms, end_ms: dedicated ? cue.end_ms : undefined })
    }
  }
  return candidates(markers, bounds)
}

/** embeddedChapters 接收显式选择的媒体、当前区间和中断信号，返回 MP4/M4A 内嵌章节候选。没有可核对的章节时给出本机错误。
 * 只沿 moov/udta/chpl 读取元数据。跳过媒体数据区，限制盒数量、读取尺寸和层数，损坏长度不能触发无限扫描或整文件分配。
 */
export async function embeddedChapters(file: File, bounds: Interval, signal: AbortSignal) {
  const invalid = new Error('无法识别内嵌章节，可从原文字幕识别、导入章节轨或手动添加。')
  /** read 接收文件偏移和长度，异步返回局部视图。切换文件或退出后丢弃迟到结果，读取权限失效时向编辑器报告。 */
  async function read(start: number, size: number) {
    signal.throwIfAborted()
    const data = await file.slice(start, start + size).arrayBuffer()
    signal.throwIfAborted()
    if (data.byteLength !== size) throw invalid
    return new DataView(data)
  }
  let start = 0
  let end = file.size
  let count = 0
  for (const expected of ['moov','udta','chpl']) {
    let found = false
    while (start + 8 <= end && ++count <= 1024) {
      const header = await read(start, Math.min(16, end - start))
      const type = String.fromCharCode(header.getUint8(4),header.getUint8(5),header.getUint8(6),header.getUint8(7))
      const size = header.getUint32(0)
      const bytes = size === 1 ? 16 : 8
      if (header.byteLength < bytes) throw invalid
      const length = size === 1 ? Number(header.getBigUint64(8)) : size || end - start
      if (!Number.isSafeInteger(length) || length < bytes || length > end - start) throw invalid
      if (type === expected) {
        end = start + length
        start += bytes
        found = true
        break
      }
      start += length
    }
    if (!found) throw invalid
  }
  if (end - start < 5 || end - start > 70000) throw invalid
  const data = await read(start, end - start)
  // 版本一在标志后含四个保留字节。每条时间使用一千万分之一秒，转换为项目统一的整数毫秒后再检查先后。
  if (data.getUint8(0) > 1) throw invalid
  let offset = data.getUint8(0) === 1 ? 8 : 4
  if (offset >= data.byteLength) throw invalid
  const n = data.getUint8(offset++)
  const markers: Marker[] = []
  const decoder = new TextDecoder('utf-8', { fatal: true })
  for (let i = 0; i < n; i++) {
    if (offset + 9 > data.byteLength) throw invalid
    const at = Number((data.getBigUint64(offset) + 5000n) / 10000n)
    const size = data.getUint8(offset + 8)
    offset += 9
    if (offset + size > data.byteLength || !Number.isSafeInteger(at) || (i && markers[i-1].start_ms >= at)) throw invalid
    const title = decoder.decode(new Uint8Array(data.buffer, offset, size)).trim()
    markers.push({ start_ms: at, title: title || '第 ' + (i + 1) + ' 章' })
    offset += size
  }
  return candidates(markers, bounds)
}
