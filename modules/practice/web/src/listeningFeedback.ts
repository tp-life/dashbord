// 跟读与听写共享文字对照。差异只定位到要重听的原句词组，不能证明读音正确与否，也不把识别误差写入成绩。
export type ListeningCue = { position: number; expected: string; heard: string; phrase: string; hint: string }

/** words 接收原始字符串 text，返回保留数字、缩写和连字符的单词。不含英文的自评返回空数组，无外部错误。 */
function words(text: string): string[] {
  return text.replaceAll('’', "'").match(/[a-z0-9]+(?:['-][a-z0-9]+)*/ig) || []
}

/** promptFor 接收目标词 expected 和作答词 heard，返回针对当前差异的回听提示。拼写只能引导复核，不参与发音判分。 */
function promptFor(expected: string, heard: string) {
  if (!expected) return '听前后词之间是否有停顿，检查是否重复或多记了词。'
  if (/^(a|an|the|and|of|to|for|at|in|is|are|was|were|have|has|do|can)$/i.test(expected))
    return '先慢放再恢复原速，留意短词的弱读和前后连读。'
  if (/\d/.test(expected)) return '单独读出数字和单位，再按原句语速复述。'
  if (/(ed|s|ing)$/i.test(expected)) return '重点听词尾，再核对单复数、时态或进行形式。'
  return heard ? '分别慢读两个词，比较重读音节、元音和末尾辅音。' : '先单听该词，再跟读前后词组，留意连读时的词界。'
}

/** listeningCues 接收原句 sentence 与作答 answer（string），返回按原句顺序定位的替换、遗漏和多余词或空数组。
 * 只计算有界文本的最短编辑路径，避免一次漏词引起后续全部错位。超长输入保留首处差异的基础核对路径。
 */
export function listeningCues(sentence: string, answer: string): ListeningCue[] {
  const a = words(sentence), b = words(answer)
  if (!a.length || !b.length || a.length * b.length > 250000) return []
  const width = b.length + 1
  const d = new Uint16Array((a.length + 1) * width)
  const left = a.map(w => w.toLowerCase()), right = b.map(w => w.toLowerCase())
  // 从句末向前计算剩余编辑次数，回溯时优先保留原句已匹配的前缀，重复词时定位稳定。
  for (let i = a.length; i >= 0; i--) {
    for (let j = b.length; j >= 0; j--) {
      const k = i * width + j
      d[k] = i === a.length ? b.length - j : j === b.length ? a.length - i :
        left[i] === right[j] ? d[k + width + 1] : 1 + Math.min(d[k + 1], d[k + width], d[k + width + 1])
    }
  }
  const cues: ListeningCue[] = []
  let i = 0, j = 0
  while (i < a.length || j < b.length) {
    if (left[i] === right[j]) { i++; j++; continue }
    const k = i * width + j
    const replace = i < a.length && j < b.length && d[k] === d[k + width + 1] + 1
    const missing = !replace && i < a.length && d[k] === d[k + width] + 1
    const expected = replace || missing ? a[i] : ''
    const heard = missing ? '' : b[j]
    cues.push({ position: i + 1, expected, heard, phrase: a.slice(Math.max(0, i - 2), i + 3).join(' '), hint: promptFor(expected, heard) })
    if (replace || missing) i++
    if (!missing) j++
  }
  return cues
}
