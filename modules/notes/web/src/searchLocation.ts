/** 笔记搜索、引用与问答共用的瞬时定位。只驻留在当前窗口内，不同步、不备份、不修改正文。 */
import { useEffect, type RefObject } from 'react'
import { openNote, type Note, type NoteQueryHit } from './api'

export type SearchLocation = {
  paragraph_index: number
  snippet: string
  anchor_id?: string
  updated_at?: string
  needle?: string
  offset?: number
}
let pending: { id: string; location: SearchLocation; until: number } | null = null
const eventName = 'notes:locate-result'

/** 判断字符串 id 对应页面是否有待处理的显式定位，返回布尔值，无异常。过期请求不能覆盖续读位置。 */
export function hasSearchLocation(id: string): boolean {
  return pending?.id === id && pending.until > Date.now()
}

/** 记录页面 noteId、段落 location 并导航。无返回值，编辑器异步挂载时也能在首帧消费位置。 */
export function openSearchLocation(noteId: string, location: SearchLocation, secondary = false): void {
  pending = { id: noteId, location, until: Date.now() + 30000 }
  if (secondary) window.dispatchEvent(new CustomEvent('notes:open-secondary', { detail: noteId }))
  else openNote(noteId)
  window.dispatchEvent(new Event(eventName))
}

/** 按命中 hit 和位置序号 index 打开页面。无正文命中时使用页首，secondary 指定对照栏，无返回值和异常。 */
export function openSearchHit(hit: NoteQueryHit, index = 0, secondary = false): void {
  openSearchLocation(hit.id, { paragraph_index: -1, snippet: '', ...hit.matches?.[index], updated_at: hit.updated_at }, secondary)
}

/** 查找目标块。参数 root 为当前窗格容器，loc 为段落线索，返回可见块或空值，不修改富文本节点。 */
function targetBlock(root: HTMLElement, loc: SearchLocation): HTMLElement | null {
  if (loc.anchor_id) {
    const anchor = root.querySelector<HTMLElement>(`[data-note-anchor="${CSS.escape(loc.anchor_id)}"]`)
    if (anchor) return anchor.hidden ? anchor.nextElementSibling as HTMLElement | null : anchor
  }
  const blocks = [...root.querySelectorAll<HTMLElement>('.note-prose > :not([hidden]), .ProseMirror > *')]
  const expected = blocks[loc.paragraph_index]
  const snippet = loc.snippet.replace(/^…|…$/g, '').trim().toLowerCase()
  const needle = loc.needle?.toLowerCase() || snippet.slice(0, 32)
  if (!needle) return expected || null
  const candidates = blocks.filter((el) => el.textContent?.toLowerCase().includes(needle))
  // 相同词可能散布多段，先使用正确的原段号，发生编辑后再优先匹配上下文。
  if (candidates.includes(expected)) return expected
  const exact = snippet ? candidates.find((el) => el.textContent?.toLowerCase().includes(snippet)) : undefined
  return exact || candidates[0] || null
}

/**
 * 当前页面 note 已加载且 root（容器引用）可用后定位。notify 为失效提示回调。无返回值。
 * 页面切换和 React 重挂载必须撤销前一帧，避免较慢的旧页面窃取新位置。不会写入光标或触发自动保存。
 */
export function useSearchLocation(note: Note | null, root: RefObject<HTMLElement | null>, notify: (message: string) => void) {
  useEffect(() => {
    if (!note || (note.locked && !note.unlocked)) return
    let frame = 0
    /** 处理同页重复跳转。无参数或返回值，编辑器未挂载时等待下一次就绪。 */
    const locate = () => {
      if (!hasSearchLocation(note.id)) return
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => {
        const host = root.current
        if (!pending || !host || !hasSearchLocation(note.id)) return
        const loc = pending.location
        pending = null
        const block = targetBlock(host, loc)
        if (!block && (loc.paragraph_index >= 0 || loc.anchor_id)) notify('原文已变化，未找到对应位置，已打开笔记。')
        for (let el = block?.parentElement; el && el !== host; el = el.parentElement) {
          if (el instanceof HTMLDetailsElement) el.open = true
        }
        ;(block || host).scrollIntoView({ block: block ? 'center' : 'start' })
        if (block && !matchMedia('(prefers-reduced-motion: reduce)').matches) {
          block.animate?.([{ backgroundColor: 'rgba(245, 185, 55, .42)' }, { backgroundColor: 'transparent' }], { duration: 2300 })
        }
      })
    }
    locate()
    window.addEventListener(eventName, locate)
    return () => { cancelAnimationFrame(frame); window.removeEventListener(eventName, locate) }
  }, [note, root, notify])
}
