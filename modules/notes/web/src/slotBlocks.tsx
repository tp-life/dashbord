import { Node, type Editor } from '@tiptap/core'
import { NodeViewWrapper, ReactNodeViewRenderer, type NodeViewProps } from '@tiptap/react'
import type { BlockSlotContribution } from '@workbench/sdk'
import { blockNodeName, isBuiltinBlock, matchBlockLine, ownerOf, rawFromAttrs, rawObject, serializeBlock, type RawAttrs } from './blockHtml'
import { ContributedBlock } from './blockView'
import { PreservedReference } from './PreservedReference'

/*
 * The generic TipTap side of notes.content.block (Phase 3B): one atom node per contributed block type
 * plus a catch-all node that keeps any other `<div data-…></div>` block untouched. Both store the
 * element's raw attributes and its original Markdown line; the line is written back verbatim until
 * the block is edited, so documents round-trip byte for byte whatever is switched on.
 */

const rawOfElement = (el: HTMLElement): RawAttrs => Array.from(el.attributes).map((a) => [a.name.toLowerCase(), a.value] as [string, string])

const sharedAttrs = {
  raw: { default: [] as RawAttrs, rendered: false, parseHTML: (el: HTMLElement) => rawOfElement(el) },
  /** The block's original Markdown (cleared once the block's attributes change). */
  source: { default: '', rendered: false, parseHTML: () => '' },
}

const markdownOf = (node: any): string => {
  const raw: RawAttrs = node?.attrs?.raw || []
  return node?.attrs?.source || (raw.length ? serializeBlock(raw) : '')
}

function contributedView(c: BlockSlotContribution, getMeta: () => Record<string, any>) {
  return function ContributedNodeView({ node, updateAttributes, deleteNode, editor }: NodeViewProps) {
    return (
      <NodeViewWrapper contentEditable={false} className="note-slot-block" data-slot-block={c.dataAttr} data-drag-handle="">
        <ContributedBlock
          c={c}
          raw={node.attrs.raw as RawAttrs}
          editable={editor.isEditable}
          meta={getMeta()}
          onUpdateRaw={(raw) => updateAttributes({ raw, source: '' })}
          onRemove={deleteNode}
        />
      </NodeViewWrapper>
    )
  }
}

/** 输入节点属性 node，返回保留原文的只读区块。外部引用不可用时显示占位，无持久化副作用。 */
function PreservedNodeView({ node }: NodeViewProps) {
  return (
    <NodeViewWrapper contentEditable={false} className="note-slot-block" data-drag-handle="">
      <PreservedReference raw={node.attrs.raw as RawAttrs} />
    </NodeViewWrapper>
  )
}

/** TipTap node for one contributed block type. */
export function contributedBlockNode(c: BlockSlotContribution, getMeta: () => Record<string, any>) {
  const name = blockNodeName(c)
  return Node.create({
    name,
    group: 'block',
    atom: true,
    selectable: true,
    draggable: true,
    priority: 120,
    addAttributes: () => sharedAttrs,
    parseHTML() {
      return [{ tag: `div[${c.dataAttr}]`, getAttrs: (el: HTMLElement) => (ownerOf(rawOfElement(el), [c]) ? null : false) }]
    },
    renderHTML({ node }: any) {
      return ['div', rawObject(node.attrs.raw || [])]
    },
    addNodeView() {
      return ReactNodeViewRenderer(contributedView(c, getMeta))
    },
    markdownTokenName: 'slotBlock',
    parseMarkdown: (token: any, helpers: any) => (ownerOf(token.attrs, [c]) ? helpers.createNode(name, { raw: token.attrs, source: token.html }) : []),
    renderMarkdown: markdownOf,
  } as any)
}

/**
 * Keeps every other `<div data-…></div>` block (module off or missing, unknown type) exactly as written.
 * It also owns the Markdown tokenizer: marked hands each block line to the contributed nodes first.
 */
export const PreservedBlock = Node.create({
  name: 'preservedBlock',
  group: 'block',
  atom: true,
  selectable: true,
  draggable: true,
  priority: 40,
  addAttributes: () => sharedAttrs,
  parseHTML() {
    return [
      {
        tag: 'div',
        priority: 10,
        getAttrs: (el: HTMLElement) => {
          const raw = rawOfElement(el)
          return el.childNodes.length === 0 && raw[0]?.[0].startsWith('data-') && !isBuiltinBlock(raw) ? null : false
        },
      },
    ]
  },
  renderHTML({ node }: any) {
    return ['div', rawObject(node.attrs.raw || [])]
  },
  addNodeView() {
    return ReactNodeViewRenderer(PreservedNodeView)
  },
  // Same token as the contributed nodes (registered after them, priority 40): it takes what none of them owns.
  markdownTokenName: 'slotBlock',
  markdownTokenizer: {
    name: 'slotBlock',
    level: 'block',
    start: (src: string) => src.indexOf('<div data-'),
    tokenize(src: string) {
      const m = matchBlockLine(src)
      return m ? { type: 'slotBlock', raw: m.raw, html: m.html, attrs: m.attrs } : undefined
    },
  },
  parseMarkdown: (token: any, helpers: any) => helpers.createNode('preservedBlock', { raw: token.attrs, source: token.html }),
  renderMarkdown: markdownOf,
} as any)

/** The TipTap extensions for the block slot's current contributions. */
export function slotBlockExtensions(contributions: BlockSlotContribution[], getMeta: () => Record<string, any>) {
  return [...contributions.map((c) => contributedBlockNode(c, getMeta)), PreservedBlock]
}

/** Inserts a contributed block (by data attribute or contribution id) with the contribution's attributes. */
export function insertSlotBlock(editor: Editor, contributions: BlockSlotContribution[], blockType: string, attrs: Record<string, any>): boolean {
  const c = contributions.find((x) => x.dataAttr === blockType || x.id === blockType || blockNodeName(x) === blockType)
  if (!c) return false
  const raw = rawFromAttrs(c, attrs)
  const chain = editor.chain().focus().insertContent({ type: blockNodeName(c), attrs: { raw, source: '' } })
  // Keep a paragraph after a block inserted at the very end, so typing can go on below it.
  chain.command(({ tr, state }) => {
    const last = state.doc.lastChild
    if (last && last.type.name === blockNodeName(c)) tr.insert(state.doc.content.size, state.schema.nodes.paragraph.create())
    return true
  })
  return chain.run()
}

/** Raw attributes of every contributed block of a type in the document (for removal prompts). */
export function blockKeys(editor: Editor, c: BlockSlotContribution): Map<string, RawAttrs> {
  const name = blockNodeName(c)
  const out = new Map<string, RawAttrs>()
  editor.state.doc.descendants((node) => {
    if (node.type.name === name) {
      const raw = node.attrs.raw as RawAttrs
      out.set(serializeBlock(raw), raw)
    }
  })
  return out
}
