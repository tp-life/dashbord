/** 专注辅助只读取编辑器选区并添加视图装饰，不修改文档、Markdown 或撤销历史。 */
import { useEffect, useLayoutEffect } from 'react'
import type { Editor } from '@tiptap/react'
import { Plugin, PluginKey } from '@tiptap/pm/state'
import { Decoration, DecorationSet } from '@tiptap/pm/view'

const paragraphKey = new PluginKey('notesWritingParagraph')

/**
 * 为 editor（Editor | null，当前块编辑器）启用 paragraph（boolean，段落聚焦）与
 * typewriter（boolean，输入行居中）。返回 void。编辑器未挂载或已销毁时跳过，无异步写操作。
 */
export function useWritingEditor(editor: Editor | null, paragraph: boolean, typewriter: boolean) {
  useEffect(() => {
    if (!editor || !paragraph || editor.isDestroyed) return
    editor.registerPlugin(new Plugin({
      key: paragraphKey,
      props: {
        /** 从 state（EditorState）生成当前文本块的 DecorationSet。跨段选择或原子节点不淡化，无异常。 */
        decorations(state) {
          const { $head, empty } = state.selection
          if (!empty || !$head.depth || !$head.parent.isTextblock) return DecorationSet.empty
          return DecorationSet.create(state.doc, [
            Decoration.node($head.before(), $head.after(), { class: 'writing-current' }),
          ])
        },
      },
    }))
    return () => {
      if (!editor.isDestroyed) editor.unregisterPlugin(paragraphKey)
    }
  }, [editor, paragraph])

  useLayoutEffect(() => {
    if (!editor || !typewriter || editor.isDestroyed) return
    const scroller = editor.view.dom.closest<HTMLElement>('.note-writing')
    const paper = editor.view.dom.closest<HTMLElement>('.writing-paper')
    if (!scroller || !paper) return

    // 上下留白让首行和末行都能居中。把留白与本次效果绑定，退出时可在浏览器重排前取得真实高度。
    scroller.setAttribute('data-typewriter', '')
    let frame = 0
    /** 无参数，无返回值。每帧只读一次实际光标位置，选中文字、输入法组词或手动浏览时不抢滚动。 */
    function center() {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => {
        if (!editor || editor.isDestroyed || !scroller || editor.view.composing || !editor.state.selection.empty) return
        const caret = editor.view.coordsAtPos(editor.state.selection.head)
        const viewport = scroller.getBoundingClientRect()
        scroller.scrollTop += (caret.top + caret.bottom - viewport.top - viewport.bottom) / 2
      })
    }
    center()
    const dom = editor.view.dom
    editor.on('selectionUpdate', center)
    editor.on('update', center)
    dom.addEventListener('compositionend', center)
    const observer = new ResizeObserver(center)
    observer.observe(scroller)
    observer.observe(dom)
    return () => {
      observer.disconnect()
      editor.off('selectionUpdate', center)
      editor.off('update', center)
      dom.removeEventListener('compositionend', center)
      cancelAnimationFrame(frame)
      // 先测量再去掉留白。先去掉会使文末的滚动位置被浏览器截断，关闭居中时正文会跳走。
      const top = scroller.scrollTop
      const padding = parseFloat(getComputedStyle(paper).paddingTop) || 0
      scroller.removeAttribute('data-typewriter')
      scroller.scrollTop = Math.max(0, top - padding)
    }
  }, [editor, typewriter])
}
