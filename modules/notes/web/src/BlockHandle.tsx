import { useCallback, useEffect, useRef, useState } from 'react'
import type { Editor } from '@tiptap/react'
import { TextSelection } from '@tiptap/pm/state'
import {
  ArrowDown,
  ArrowUp,
  CheckSquare,
  Code2,
  Copy,
  GripVertical,
  Heading1,
  Heading2,
  Heading3,
  List,
  Pilcrow,
  Plus,
  Quote,
  Trash2,
} from 'lucide-react'
import { Floating } from './rich'
import { deleteCurrentBlock, duplicateCurrentBlock, moveCurrentBlock, moveTopLevelBlock } from './shortcuts'

interface HoveredBlock {
  index: number
  pos: number
  nodeSize: number
  top: number
}

/**
 * Left-gutter hover handle for top-level blocks inside `.note-editor`:
 * - "+" inserts a new paragraph below and opens the "/" menu.
 * - Dragging the grip handle reorders top-level blocks with a drop indicator line.
 * - Clicking the grip handle opens a quick block-transform & action menu.
 */
export function BlockHandle({ editor, containerRef, onCapture, onSchedule }: { editor: Editor; containerRef: React.RefObject<HTMLDivElement | null>; onCapture?:(text:string)=>void; onSchedule?:()=>void }) {
  const [hovered, setHovered] = useState<HoveredBlock | null>(null)
  const [menu, setMenu] = useState<{ rect: DOMRect; block: HoveredBlock } | null>(null)
  const [dropLineTop, setDropLineTop] = useState<number | null>(null)

  const draggingRef = useRef<{ fromIndex: number; startY: number; active: boolean; targetIndex: number } | null>(null)
  const menuOpenRef = useRef(false)
  menuOpenRef.current = !!menu

  const getTopLevelBlocks = useCallback((): { index: number; pos: number; nodeSize: number; el: HTMLElement }[] => {
    const pm = containerRef.current?.querySelector('.ProseMirror') as HTMLElement | null
    if (!pm) return []
    const res: { index: number; pos: number; nodeSize: number; el: HTMLElement }[] = []
    let pos = 0
    const { doc } = editor.state
    const children = Array.from(pm.children) as HTMLElement[]
    for (let i = 0; i < doc.childCount; i++) {
      const node = doc.child(i)
      const dom = editor.view.nodeDOM(pos)
      const el = (dom instanceof HTMLElement ? dom : children[i]) as HTMLElement | undefined
      if (el) res.push({ index: i, pos, nodeSize: node.nodeSize, el })
      pos += node.nodeSize
    }
    return res
  }, [editor, containerRef])

  useEffect(() => {
    const container = containerRef.current
    if (!container) return

    const onMove = (e: MouseEvent) => {
      if (draggingRef.current?.active || menuOpenRef.current) return
      const pm = container.querySelector('.ProseMirror') as HTMLElement | null
      if (!pm) return
      const pmRect = pm.getBoundingClientRect()
      // Keep visible while moving into the left gutter (-54px) or across the editor body.
      if (e.clientX < pmRect.left - 56 || e.clientX > pmRect.right + 16 || e.clientY < pmRect.top - 8 || e.clientY > pmRect.bottom + 8) {
        setHovered(null)
        return
      }
      const cRect = container.getBoundingClientRect()
      const blocks = getTopLevelBlocks()
      for (const b of blocks) {
        const r = b.el.getBoundingClientRect()
        if (e.clientY >= r.top - 6 && e.clientY <= r.bottom + 6) {
          const lineTop = Math.round(r.top - cRect.top + Math.min(4, Math.max(0, (r.height - 22) / 2)))
          setHovered((prev) =>
            prev && prev.index === b.index && prev.pos === b.pos && Math.abs(prev.top - lineTop) <= 1
              ? prev
              : { index: b.index, pos: b.pos, nodeSize: b.nodeSize, top: lineTop },
          )
          return
        }
      }
    }

    const onLeave = () => {
      if (!draggingRef.current?.active && !menuOpenRef.current) setHovered(null)
    }

    container.addEventListener('mousemove', onMove)
    container.addEventListener('mouseleave', onLeave)
    return () => {
      container.removeEventListener('mousemove', onMove)
      container.removeEventListener('mouseleave', onLeave)
    }
  }, [containerRef, getTopLevelBlocks])

  // Clear hover when document structure changes while not dragging.
  useEffect(() => {
    const onUpdate = () => {
      if (!draggingRef.current?.active && !menuOpenRef.current) setHovered(null)
    }
    editor.on('update', onUpdate)
    return () => {
      editor.off('update', onUpdate)
    }
  }, [editor])

  const focusBlock = (block: HoveredBlock) => {
    const safePos = Math.min(block.pos + 1, editor.state.doc.content.size)
    const tr = editor.state.tr.setSelection(TextSelection.near(editor.state.doc.resolve(safePos)))
    editor.view.dispatch(tr)
    editor.view.focus()
  }

  const handleAddBelow = () => {
    if (!hovered) return
    const insertAt = Math.min(hovered.pos + hovered.nodeSize, editor.state.doc.content.size)
    editor
      .chain()
      .focus()
      .insertContentAt(insertAt, { type: 'paragraph' })
      .setTextSelection(insertAt + 1)
      .insertContent('/')
      .run()
  }

  const handleGripPointerDown = (e: React.PointerEvent<HTMLButtonElement>) => {
    if (!hovered || e.button !== 0) return
    e.preventDefault()
    const targetBlock = hovered
    const btnRect = e.currentTarget.getBoundingClientRect()
    draggingRef.current = { fromIndex: targetBlock.index, startY: e.clientY, active: false, targetIndex: targetBlock.index }

    const onPointerMove = (ev: PointerEvent) => {
      const d = draggingRef.current
      if (!d) return
      if (!d.active && Math.abs(ev.clientY - d.startY) > 5) {
        d.active = true
        setMenu(null)
      }
      if (!d.active) return
      const container = containerRef.current
      if (!container) return
      const cRect = container.getBoundingClientRect()
      const blocks = getTopLevelBlocks()
      if (!blocks.length) return

      let targetIndex = blocks.length
      let lineY = blocks[blocks.length - 1].el.getBoundingClientRect().bottom - cRect.top + 3
      for (let i = 0; i < blocks.length; i++) {
        const r = blocks[i].el.getBoundingClientRect()
        const mid = (r.top + r.bottom) / 2
        if (ev.clientY < mid) {
          targetIndex = i
          lineY = r.top - cRect.top - 3
          break
        }
      }
      d.targetIndex = targetIndex
      setDropLineTop(Math.round(lineY))
    }

    const onPointerUp = () => {
      window.removeEventListener('pointermove', onPointerMove)
      window.removeEventListener('pointerup', onPointerUp)
      const d = draggingRef.current
      draggingRef.current = null
      setDropLineTop(null)
      if (!d) return
      if (d.active) {
        moveTopLevelBlock(editor, d.fromIndex, d.targetIndex)
        setHovered(null)
      } else {
        setMenu((cur) => (cur && cur.block.pos === targetBlock.pos ? null : { rect: btnRect, block: targetBlock }))
      }
    }

    window.addEventListener('pointermove', onPointerMove)
    window.addEventListener('pointerup', onPointerUp)
  }

  const runOnBlock = (fn: () => void) => {
    if (!menu) return
    focusBlock(menu.block)
    fn()
    setMenu(null)
    setHovered(null)
  }

  return (
    <>
      <div
        className="note-block-gutter"
        data-visible={hovered || menu ? 'true' : 'false'}
        style={{ top: hovered?.top ?? menu?.block.top ?? 0 }}
        onMouseDown={(e) => e.preventDefault()}
      >
        <button type="button" className="note-block-btn" title="在下方插入块（打开 / 菜单）" aria-label="在下方插入块" onClick={handleAddBelow}>
          <Plus className="h-3.5 w-3.5" />
        </button>
        <button
          type="button"
          className="note-block-btn cursor-grab active:cursor-grabbing"
          title="拖拽排序 · 点击打开块菜单"
          aria-label="拖拽或操作当前块"
          onPointerDown={handleGripPointerDown}
        >
          <GripVertical className="h-3.5 w-3.5" />
        </button>
      </div>

      {dropLineTop !== null && <div className="note-block-drop" style={{ top: dropLineTop }} />}

      {menu && (
        <Floating rect={menu.rect} onClose={() => setMenu(null)} width={196}>
          <div className="px-1.5 pb-1 text-[11px] text-muted-soft">转换为</div>
          <div className="grid grid-cols-2 gap-0.5">
            {(
              [
                ['正文', Pilcrow, () => editor.chain().focus().setParagraph().run()],
                ['标题 1', Heading1, () => editor.chain().focus().setHeading({ level: 1 }).run()],
                ['标题 2', Heading2, () => editor.chain().focus().setHeading({ level: 2 }).run()],
                ['标题 3', Heading3, () => editor.chain().focus().setHeading({ level: 3 }).run()],
                ['待办', CheckSquare, () => editor.chain().focus().toggleTaskList().run()],
                ['无序列表', List, () => editor.chain().focus().toggleBulletList().run()],
                ['引用', Quote, () => editor.chain().focus().toggleBlockquote().run()],
                ['代码块', Code2, () => editor.chain().focus().toggleCodeBlock().run()],
              ] as const
            ).map(([label, Icon, act]) => (
              <button
                key={label}
                type="button"
                className="flex items-center gap-1.5 rounded-md px-2 py-1 text-left text-[12.5px] text-body hover:bg-surface-strong hover:text-ink"
                onClick={() => runOnBlock(act)}
              >
                <Icon className="h-3.5 w-3.5 shrink-0 text-muted" />
                <span className="truncate">{label}</span>
              </button>
            ))}
          </div>
          <div className="my-1.5 border-t border-hairline-soft" />
          <div className="flex flex-col">
            {onCapture && <button type="button" className="ui-btn ui-btn-sm ui-btn-ghost" onClick={()=>runOnBlock(()=>{
              const node=editor.state.doc.child(menu.block.index)
              onCapture(node.textBetween(0,node.content.size,'\n'))
            })}>加入收件箱并整理</button>}
            {onSchedule && <button type="button" className="ui-btn ui-btn-sm ui-btn-ghost" onClick={()=>runOnBlock(()=>{
              const start=menu.block.pos+1
              const end=menu.block.pos+menu.block.nodeSize-1
              editor.chain().focus().setTextSelection({from:start,to:end}).run()
              onSchedule()
            })}>转为日程</button>}
            <button
              type="button"
              className="flex items-center gap-2 rounded-md px-2 py-1 text-left text-[12.5px] hover:bg-surface-strong"
              onClick={() => runOnBlock(() => moveCurrentBlock(editor, -1))}
            >
              <ArrowUp className="h-3.5 w-3.5 text-muted" /> 上移
            </button>
            <button
              type="button"
              className="flex items-center gap-2 rounded-md px-2 py-1 text-left text-[12.5px] hover:bg-surface-strong"
              onClick={() => runOnBlock(() => moveCurrentBlock(editor, 1))}
            >
              <ArrowDown className="h-3.5 w-3.5 text-muted" /> 下移
            </button>
            <button
              type="button"
              className="flex items-center gap-2 rounded-md px-2 py-1 text-left text-[12.5px] hover:bg-surface-strong"
              onClick={() => runOnBlock(() => duplicateCurrentBlock(editor))}
            >
              <Copy className="h-3.5 w-3.5 text-muted" /> 复制块
            </button>
            <button
              type="button"
              className="flex items-center gap-2 rounded-md px-2 py-1 text-left text-[12.5px] text-tone-error hover:bg-surface-strong"
              onClick={() => runOnBlock(() => deleteCurrentBlock(editor))}
            >
              <Trash2 className="h-3.5 w-3.5" /> 删除块
            </button>
          </div>
        </Floating>
      )}
    </>
  )
}
