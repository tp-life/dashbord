/** 项目助手的引用只关联当前回答内的已授权资料序号。模型文字没有导航、授权、执行或跨轮检索能力。 */
export type CitationLine = {
  text: string
  numbers: number[]
  invalid: boolean
  overflow: boolean
}

/** 接收 text（单个回答栏目的纯文本）和 count（本轮服务端来源数量），返回按原顺序排列的文字与可定位的资料编号，无异常。
 * 仅承认独立的十进制正整数标记。无效或缺失引用保留在原文中，方便核对模型实际输出。
 * 每行对同一份资料只提供一个定位按钮。异常长回复的尾部仍显示原文，避免大量空行或编号撑满会话的交互控件。
 */
export function citationLines(text: string, count: number): CitationLine[] {
  const lines: CitationLine[] = []
  let start = 0
  while (start < text.length) {
    if (lines.length === 80) {
      lines.push({ text: text.slice(start), numbers: [], invalid: false, overflow: true })
      break
    }
    const end = text.indexOf('\n', start)
    const line = text.slice(start, end < 0 ? text.length : end)
    const numbers = new Set<number>()
    let invalid = false
    // 从左向右匹配，每段仅解析同一对方括号内的内容。禁止将地址、路径、实体标识或小数转换为序号。
    for (const match of line.matchAll(/\[资料([^[\]]*)\]/g)) {
      const raw = match[1]
      const number = Number(raw)
      if (!/^[1-9][0-9]*$/.test(raw) || !Number.isSafeInteger(number) || !Number.isSafeInteger(count) || number > count) {
        invalid = true
        continue
      }
      numbers.add(number)
    }
    lines.push({ text: line, numbers: [...numbers], invalid, overflow: false })
    if (end < 0) break
    start = end + 1
  }
  return lines
}
