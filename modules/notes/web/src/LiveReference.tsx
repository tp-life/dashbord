/** 实时引用不持久化源文。新窗口、权限变更或同步后均从笔记服务重新核权，锁定和失效不会保留旧预览。 */
import { useEffect, useState } from 'react'
import { Node } from '@tiptap/core'
import { NodeViewWrapper, ReactNodeViewRenderer, type NodeViewProps } from '@tiptap/react'
import { capturesApi, type ResolvedReference } from './api'
import { useLiveEvent } from './runtime'
import { openSearchLocation } from './searchLocation'

const refLine = /^ {0,3}<div data-note-ref="([A-Za-z0-9_-]{8,64})" data-anchor="([A-Za-z0-9_-]{8,64}|)"><\/div>[ \t]*(?:\r?\n+|$)/
const labels = {
  ok: '',
  cycle: '循环或引用过深',
  pending_sync: '等待同步',
  locked: '来源已加锁',
  deleted: '来源已删除',
  missing: '来源段落已失效',
}

/** 接收段落、页面 ID 及已访问路径，返回动态引用卡片。离线、权限拒绝与循环只显示状态和跳转，不缓存正文。 */
export function LiveReference({ noteId, anchorId, visited = [] }: { noteId: string; anchorId: string; visited?: string[] }) {
  const [generation, refresh] = useState(0)
  const [ref, setRef] = useState<ResolvedReference | null>(null)
  const path = visited.join(',')
  useLiveEvent((event) => {
    if (event.type === 'notes.changed' || event.type === 'reset') {
      setRef(null)
      refresh((n) => n + 1)
    }
  })
  useEffect(() => {
    let current = true
    setRef(null)
    void capturesApi.resolveReference(anchorId, noteId, path ? path.split(',') : []).then(
      (value) => {
        if (current) setRef(value)
      },
      () => {
        if (current) setRef({ status: 'pending_sync' })
      },
    )
    return () => {
      current = false
    }
  }, [anchorId, noteId, path, generation])
  const jump = () => {
    if (ref?.note_id)
      openSearchLocation(ref.note_id, {
        anchor_id: ref.anchor_id,
        paragraph_index: ref.paragraph_index || 0,
        snippet: ref.content?.slice(0, 60) || '',
        updated_at: ref.updated_at,
      })
  }
  // 仅把通过逐跳校验的文本作为 React 文本输出，不能把来源页面的 HTML 当作当前页面的可执行组件。
  const lines = ref?.status === 'ok' ? ref.content?.slice(0, 2000).split('\n') || [] : []
  let fence = ''
  return (
    <div className="my-2 rounded-r border-l-2 border-primary bg-surface-strong px-3 py-2 text-sm" contentEditable={false}>
      <button type="button" className="text-xs text-primary hover:underline" onClick={jump} disabled={!ref?.note_id}>
        实时引用 · {ref ? (ref.status === 'ok' ? ref.note_title || '无标题' : labels[ref.status]) : '正在核对来源…'} ↗
      </button>
      {lines.map((line, index) => {
        const ticks = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(line)
        if (ticks) {
          if (!fence) fence = ticks[1]
          else if (ticks[1].startsWith(fence) && !ticks[2].trim()) fence = ''
        }
        if (!fence && /^<!-- notes-(anchor|end):v1:/.test(line)) return null
        const nested = !fence && refLine.exec(line)
        if (nested)
          return <LiveReference key={index} noteId={nested[1]} anchorId={nested[2]} visited={[...visited, ref?.note_id || noteId]} />
        return (
          <div className="whitespace-pre-wrap break-words" key={index}>
            {line}
          </div>
        )
      })}
    </div>
  )
}

/** 接收富文本节点属性并返回单个动态引用，不向编辑器写回临时解析结果。 */
function LiveReferenceView({ node }: NodeViewProps) {
  return (
    <NodeViewWrapper>
      <LiveReference noteId={node.attrs.noteId} anchorId={node.attrs.anchorId} />
    </NodeViewWrapper>
  )
}

export const ReferenceBlock = Node.create({
  name: 'noteReference',
  group: 'block',
  atom: true,
  /** 无参数，返回只含标识的属性声明；缺失锚点表示整篇引用。 */
  addAttributes() {
    return {
      noteId: {
        default: '',
        parseHTML: (el) => el.getAttribute('data-note-ref') || '',
        renderHTML: (a) => ({ 'data-note-ref': a.noteId }),
      },
      anchorId: {
        default: '',
        parseHTML: (el) => el.getAttribute('data-anchor') || '',
        renderHTML: (a) => ({ 'data-anchor': a.anchorId }),
      },
    }
  },
  /** 无参数，返回受控块选择器。 */
  parseHTML() {
    return [{ tag: 'div[data-note-ref]' }]
  },
  /** 接收框架属性，返回仅用于往返的空块，不含源文。 */
  renderHTML({ HTMLAttributes }) {
    return ['div', HTMLAttributes]
  },
  /** 无参数，返回编辑器挂载器；只读预览也使用同一动态组件。 */
  addNodeView() {
    return ReactNodeViewRenderer(LiveReferenceView)
  },
  markdownTokenizer: {
    name: 'noteReference',
    level: 'block',
    start: (src) => src.indexOf('<div data-note-ref='),
    /** 接收源码字符串，返回合法标识或留给默认解析器。 */
    tokenize(src) {
      const m = refLine.exec(src)
      if (m) return { type: 'noteReference', raw: m[0], noteId: m[1], anchorId: m[2] }
    },
  },
  /** 从解析标记及助手构建引用节点，无网络调用。 */
  parseMarkdown(token, h) {
    return h.createNode('noteReference', { noteId: token.noteId, anchorId: token.anchorId })
  },
  /** 接收节点并返回受控 Markdown；非法属性不写回正文。 */
  renderMarkdown(node) {
    const raw = `<div data-note-ref="${node.attrs?.noteId}" data-anchor="${node.attrs?.anchorId}"></div>`
    return refLine.test(raw) ? raw : ''
  },
})
