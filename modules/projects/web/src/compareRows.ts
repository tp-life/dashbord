/** 只读行模型与暂存补丁完全隔离。截断时保留可核对的行号，不尝试补全缺失行。 */
export type CompareLine = { no: number; text: string; changed: boolean; noNewline?: boolean }
export type CompareRow = { header?: string; left?: CompareLine; right?: CompareLine }

/** 接收 patch（服务端提供的统一差异）和 split（是否并排），返回带原始行号的显示行。
 * 相邻删除与新增按各自原始顺序对齐，数量不同则另一侧留空。遇到上下文或新块立即结束配对，不跨块推断关系。
 * 无法识别的输入会终止当前块的定位，避免把说明或损坏内容当成合法源码。 */
export function compareRows(patch: string, split: boolean): CompareRow[] {
  const rows: CompareRow[] = []
  let left = 0
  let right = 0
  let active = false
  let previous: CompareLine[] = []
  const removed: CompareLine[] = []
  const added: CompareLine[] = []

  /** 无参数和返回值。把当前改动区追加到双栏，清空暂存行。统一视图下不积累待配对条目。 */
  function flush() {
    for (let i = 0; i < Math.max(removed.length, added.length); i++) rows.push({ left: removed[i], right: added[i] })
    removed.length = added.length = 0
  }

  for (const raw of patch.split('\n')) {
    const match = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(raw)
    if (match) {
      flush()
      previous = []
      active = true
      left = Number(match[1])
      right = Number(match[2])
      rows.push({ header: raw })
      continue
    }
    if (!active) continue
    if (raw.startsWith('\\')) {
      for (const line of previous) line.noNewline = true
      continue
    }
    const text = raw.slice(1)
    if (raw.startsWith('-')) {
      if (added.length) flush()
      const line = { no: left++, text, changed: true }
      previous = [line]
      if (split) removed.push(line)
      else rows.push({ left: line })
    } else if (raw.startsWith('+')) {
      const line = { no: right++, text, changed: true }
      previous = [line]
      if (split) added.push(line)
      else rows.push({ right: line })
    } else if (raw.startsWith(' ')) {
      flush()
      const a = { no: left++, text, changed: false }
      const b = { no: right++, text, changed: false }
      previous = [a, b]
      rows.push({ left: a, right: b })
    } else {
      flush()
      active = false
    }
  }
  flush()
  return rows
}
