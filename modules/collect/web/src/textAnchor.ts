// 收藏正文与原文划线之间的文本位置映射，索引只存在于当前阅读器。
export interface TextAnchor {
  exact: string
  prefix?: string
  suffix?: string
}

const CONTEXT = 32
/** norm 接收原始文字，返回合并空白后的字符串，不访问外部数据或抛出业务异常。 */
const norm = (s: string) => s.replace(/\s+/g, ' ')

/** textIndex 接收正文元素，返回合并空白的文字、节点与偏移映射。根节点为空时得到空索引，无外部错误。 */
export function textIndex(root: HTMLElement) {
  const nodes: Text[] = []
  const map: { n: number; o: number }[] = []
  let text = ''
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  let space = true
  for (let node = walker.nextNode() as Text | null; node; node = walker.nextNode() as Text | null) {
    const v = node.nodeValue || ''
    const ni = nodes.push(node) - 1
    for (let o = 0; o < v.length; o++) {
      const ws = /\s/.test(v[o])
      if (ws && space) continue
      text += ws ? ' ' : v[o]
      map.push({ n: ni, o })
      space = ws
    }
  }
  return { nodes, map, text }
}

export type TextIndex = ReturnType<typeof textIndex>

/** locate 接收正文索引、选文上下文与是否要求唯一最优位置，返回左闭右开区间，无匹配时返回空值。
 * 历史手动浏览仍按首个最佳候选展示。外部精确定位出现并列时放弃跳转，避免把同文异处当成用户选择的段落。
 */
export function locate(ix: TextIndex, h: TextAnchor, unique = false): [number, number] | null {
  const exact = norm(h.exact).trim()
  if (!exact) return null
  let best = -1
  let bestScore = -1
  let tied = false
  for (let i = ix.text.indexOf(exact); i >= 0; i = ix.text.indexOf(exact, i + 1)) {
    const before = ix.text.slice(Math.max(0, i - CONTEXT * 2), i)
    const after = ix.text.slice(i + exact.length, i + exact.length + CONTEXT * 2)
    let score = 0
    if (h.prefix && before.trimEnd().endsWith(norm(h.prefix).trim().slice(-12))) score += 2
    if (h.suffix && after.trimStart().startsWith(norm(h.suffix).trim().slice(0, 12))) score += 2
    if (score > bestScore) {
      best = i
      bestScore = score
      tied = false
    } else if (score === bestScore) tied = true
  }
  return best >= 0 && !(unique && tied) ? [best, best + exact.length] : null
}

/** rangeOf 接收索引和起止偏移，返回正文范围。越界返回空值，调用方需确保索引仍对应当前正文。 */
export function rangeOf(ix: TextIndex, start: number, end: number): Range | null {
  const a = ix.map[start]
  const b = ix.map[end - 1]
  if (!a || !b) return null
  const r = document.createRange()
  r.setStart(ix.nodes[a.n], a.o)
  r.setEnd(ix.nodes[b.n], b.o + 1)
  return r
}

/** selectionAnchor 接收正文、可选选区及长度上限，返回带上下文的文本锚点。空选区或跨界时返回空值。 */
export function selectionAnchor(root: HTMLElement, range?: Range, max = 2000): TextAnchor | null {
  if (!range) {
    const s = window.getSelection()
    if (!s || !s.rangeCount) return null
    range = s.getRangeAt(0)
  }
  if (!root.contains(range.commonAncestorContainer)) return null
  const exact = String(range).trim().slice(0, max)
  if (!exact) return null
  const pre = document.createRange()
  pre.selectNodeContents(root)
  pre.setEnd(range.startContainer, range.startOffset)
  const post = document.createRange()
  post.selectNodeContents(root)
  post.setStart(range.endContainer, range.endOffset)
  return { exact, prefix: norm(String(pre)).slice(-CONTEXT), suffix: norm(String(post)).slice(0, CONTEXT) }
}
