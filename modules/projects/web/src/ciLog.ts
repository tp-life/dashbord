/** CI 脱敏日志的本机阅读模型。全文检索和分段都使用服务端快照行号，不保存日志或检索记录。 */
export type LogFilter = 'all' | 'error' | 'warning'
export type LogLine = { number: number; text: string; stamp: string; kind: LogFilter }
export type LogRange = { from: number; to: number }
export const segmentSize = 100

/** 接收 log（服务端脱敏字符串），返回包含空行的快照行。末尾换行仅作终止符，空日志返回空数组，无异常。 */
export function ciLogLines(log: string): LogLine[] {
  if (!log) return []
  return log.replace(/\n$/, '').split('\n').map((raw, index) => {
    const stamp = raw.match(/^\d{4}-\d\d-\d\dT[\d:.]+Z /)?.[0] || ''
    const text = raw.slice(stamp.length)
    // 优先采用平台注解，避免把“warning: failed to ...”算成错误。普通文本只作为定位线索。
    const marker = text.match(/^##\[(error|warning)\]/i)?.[1].toLowerCase()
    const kind = marker === 'warning' || marker === 'error' ? marker
      : /\b(?:errors?|fail(?:ed|ure|ures|ing)?|fatal|panic|exception|traceback|timeout)\b|错误|失败|超时/i.test(text) ? 'error'
        : /\bwarn(?:ing|ings)?\b|警告/i.test(text) ? 'warning' : 'all'
    return { number: index + 1, stamp, text, kind }
  })
}

/** 接收 lines（全量行）、filter（线索类别）和 query（普通文本），返回升序命中行号，无异常。
 * 时间列默认隐藏，检索只匹配正文。用字面包含处理特殊字符，避免执行用户输入的正则。
 */
export function ciLogMatches(lines: LogLine[], filter: LogFilter, query: string): number[] {
  const term = query.trim().toLowerCase()
  return lines.filter(row => (filter === 'all' || row.kind === filter) &&
    (!term || row.text.toLowerCase().includes(term))).map(row => row.number)
}

/** 接收 total（总行数）和 focus（当前行号），返回以当前行为中心的连续范围，首尾尽量补满一段。空数据返回零范围，无异常。 */
export function ciLogWindow(total: number, focus: number): LogRange {
  if (!total) return { from: 0, to: 0 }
  const from = Math.max(1, Math.min(total - segmentSize + 1, focus - Math.floor(segmentSize / 2)))
  return { from, to: Math.min(total, from + segmentSize - 1) }
}

/** 接收 lines（完整快照）和 range（包含两端的选区），返回不能预览的原因或空字符串，无异常。
 * 字节预算要包含时间戳与换行。页面只做即时提示，最终校验在服务端重新取材后执行。
 */
export function ciLogSelectionError(lines: LogLine[], range: LogRange): string {
  const { from, to } = range
  if (!Number.isInteger(from) || !Number.isInteger(to) || from < 1 || to < from || to > lines.length) return '请选择有效的起止行'
  if (to - from >= 120) return '最多连续选择 120 行'
  const text = lines.slice(from - 1, to).map(row => row.stamp + row.text).join('\n')
  if (!text.replaceAll('[已隐去]', '').trim()) return '所选行只有空行或隐藏内容'
  return new TextEncoder().encode(text).length > 12000 ? '所选日志超过 12000 字节，请缩小范围' : ''
}
