/** 稳定段落的 Markdown 与富文本往返。锚点包裹一组真实可编辑块，拖动整组不会与起止标记脱离。 */
import { Node } from '@tiptap/core'

const idPattern = /^[a-zA-Z0-9_-]{8,64}$/
const opening = /^ {0,3}<!--[ \t]*notes-anchor:v1:([a-zA-Z0-9_-]{8,64})[ \t]*-->[ \t]*\r?\n/
const marker = /^ {0,3}<!--[ \t]*notes-(anchor|end):v1:([a-zA-Z0-9_-]{8,64})[ \t]*-->[ \t]*$/

/** 接收一段 Markdown 字符串，返回首个完整块和实际消费长度。代码围栏内的结束标记不生效，不匹配时返回空值。 */
export function matchAnchor(src: string) {
  const start = opening.exec(src)
  if (!start) return
  let offset = start[0].length
  let fence = ''
  let fallback = 0
  let seenContent = false
  for (const line of src.slice(offset).split('\n')) {
    const row = line.replace(/\r$/, '')
    const ticks = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(row)
    if (fence) {
      if (ticks && ticks[1].startsWith(fence) && !ticks[2].trim()) fence = ''
    } else if (ticks) {
      fence = ticks[1]
      seenContent = true
    } else {
      const m = marker.exec(row)
      if (m?.[1] === 'end' && m[2] === start[1]) {
        return {
          raw: src.slice(0, offset + line.length),
          id: start[1],
          body: src.slice(start[0].length, offset).replace(/^[\r\n]+|[\r\n]+$/g, ''),
        }
      }
      if (m) break
      if (row.trim()) seenContent = true
      else if (seenContent && !fallback) fallback = offset
    }
    offset += line.length + 1
  }
  // 旧版只有开始标记，只取首段，防止把未标记的其余每日内容划入闪记。
  const raw = src.slice(0, fallback || offset).trimEnd()
  if (seenContent) return { raw, id: start[1], body: raw.slice(start[0].length) }
}

/** 从浏览器粘贴的块属于复制，接收原节点属性，生成独立标识，避免引用跳往多个副本。 */
export function copyAnchorID(): string {
  return 'anc_' + Array.from(crypto.getRandomValues(new Uint8Array(12)), (n) => n.toString(16).padStart(2, '0')).join('')
}

export const AnchorBlock = Node.create({
  name: 'noteAnchor',
  group: 'block',
  content: 'block+',
  defining: true,
  isolating: true,
  /** 无参数，声明锚点属性；网页粘贴时替换身份，Markdown 加载则保留原值。 */
  addAttributes() {
    return { anchor: { default: '', parseHTML: () => copyAnchorID(), renderHTML: (a) => ({ 'data-note-anchor': a.anchor }) } }
  },
  /** 无参数，返回可识别的块选择器，无副作用。 */
  parseHTML() {
    return [{ tag: 'section[data-note-anchor]' }]
  },
  /** 接收框架校验后的 HTML 属性，返回可编辑的包裹节点，不渲染标记文本。 */
  renderHTML({ HTMLAttributes }) {
    return ['section', HTMLAttributes, 0]
  },
  markdownTokenizer: {
    name: 'noteAnchor',
    level: 'block',
    start: (src: string) => src.indexOf('<!-- notes-anchor:v1:'),
    /** 接收源码、已解析标记和解析器，递归处理列表、围栏等正文；无有效块时交由默认解析。 */
    tokenize(src, _tokens, lexer) {
      const block = matchAnchor(src)
      if (!block) return
      return { type: 'noteAnchor', raw: block.raw, anchor: block.id, tokens: lexer.blockTokens(block.body) }
    },
  },
  /** 接收标记和解析助手，返回保持段落身份的可编辑节点，不复制渲染缓存。 */
  parseMarkdown(token, h) {
    return h.createNode('noteAnchor', { anchor: token.anchor }, h.parseChildren(token.tokens || []))
  },
  /** 接收节点与序列化助手，返回配对注释 Markdown，异常属性只保留正文。 */
  renderMarkdown(node, h) {
    const id = node.attrs?.anchor
    const body = h.renderChildren(node.content || [], '\n\n')
    return idPattern.test(id) ? `<!-- notes-anchor:v1:${id} -->\n\n${body}\n\n<!-- notes-end:v1:${id} -->` : body
  },
})
