/** 续读只同步段落、锚点和比例，光标及精确的段内偏移按工作区存储在本浏览器。 */
import { useEffect, useRef, type RefObject } from 'react'
import type { Editor } from '@tiptap/core'
import { readingApi, type ReadingProgress } from './api'
import { useLiveEvent } from './runtime'
import { getReadingClientId, getReadingClientLabel, loadLocalNotePosition, removeLocalPositions, saveLocalNotePosition, type LocalNotePosition } from './readingClient'
import { offlineScope } from './offlineIdentity'
import { hasSearchLocation } from './searchLocation'

type Mode = 'preview' | 'edit' | 'source'
type PageRef = RefObject<HTMLElement | null>
type Progress = Pick<ReadingProgress,'paragraph_index'|'scroll_ratio'|'anchor_id'>
const privacyEvent = 'notes:reading-privacy'

/** 清除 noteId（可选 string，省略则当前工作区全部）位置并终止在途计时，无返回值，存储不可用也会通知页面。 */
export function forgetReading(noteId?: string): void {
  removeLocalPositions(offlineScope(), noteId)
  window.dispatchEvent(new CustomEvent(privacyEvent, {detail:noteId}))
}

/** 获取 root（HTMLElement，当前纸面）所属的滚动视口，返回 HTMLElement，找不到时回退文档根。 */
function viewport(root:HTMLElement):HTMLElement {
  for (let el = root.parentElement; el; el = el.parentElement) {
    if (/(auto|scroll)/.test(getComputedStyle(el).overflowY)) return el
  }
  return document.documentElement
}

/** 在 root（HTMLElement，当前纸面）里取可见块，返回 HTMLElement 数组，空页返回空数组。 */
function blocks(root:HTMLElement):HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>('.ProseMirror > :not([hidden]), .note-prose > :not([hidden])'))
}

/** 读取 root（HTMLElement，当前纸面）中的编辑器句柄，不跨栏访问。返回 Editor 或 undefined，无异常。 */
export function richEditor(root:HTMLElement):Editor | undefined {
  const editor = root.querySelector<HTMLElement & {editor?: Editor}>('.ProseMirror')?.editor
  return editor?.isDestroyed ? undefined : editor
}

/** 根据 root（当前纸面）与 mode（模式）捕获位置，返回本地与同步数据。无正文时以页首为准，不写编辑历史。 */
function capture(root:HTMLElement, mode:Mode): {local:Partial<LocalNotePosition>; progress:Progress} {
  const source = mode==='source' ? root.querySelector<HTMLTextAreaElement>('.note-source') : null
  const scroller = source && source.scrollHeight > source.clientHeight ? source : viewport(root)
  const range = Math.max(1, scroller.scrollHeight - scroller.clientHeight)
  const ratio = Math.min(1, Math.max(0, scroller.scrollTop / range))
  const progress:Progress = {scroll_ratio:ratio, paragraph_index:0}
  if (source) return {progress,local:{sourceScrollTop:source.scrollTop,sourceSelectionStart:source.selectionStart,sourceSelectionEnd:source.selectionEnd}}
  const list = blocks(root)
  const top = scroller.getBoundingClientRect().top + 105
  // 长文每次滚动只二分探测首个可见正文块，避免对每一个段落触发布局测量。
  let lo = 0, hi = list.length
  while (lo < hi) {
    const mid = (lo + hi) >>> 1
    if (list[mid].getBoundingClientRect().bottom < top) lo = mid + 1
    else hi = mid
  }
  const index = Math.min(lo, Math.max(0,list.length-1))
  const current = list[index]
  const rect = current?.getBoundingClientRect()
  progress.paragraph_index = index
  progress.anchor_id = current?.dataset.noteAnchor || (current?.previousElementSibling as HTMLElement | null)?.dataset.noteAnchor || ''
  const headings = list.slice(0,index+1).filter(el => /^H[1-6]$/.test(el.tagName))
  const selection = richEditor(root)?.state.selection
  return {progress,local:{
    richScrollRatio:ratio, paragraphIndex:index, anchorId:progress.anchor_id, section:headings.length,
    sectionOffset:headings.length ? index - list.indexOf(headings[headings.length-1]) : index,
    blockFraction:rect ? (top-rect.top) / Math.max(1,rect.height) : 0,
    ...(selection ? {richSelectionStart:selection.from, richSelectionEnd:selection.to} : {}),
  }}
}

/** 在 root（纸面）恢复 progress（分端位置）及 local（可选本机光标），无返回值。锚点失效时按章节、段落和比例回退。 */
export function jumpToProgress(root:HTMLElement | null, progress:Progress, local?:LocalNotePosition | null):void {
  if (!root) return
  const source = root.querySelector<HTMLTextAreaElement>('.note-source')
  const scroller = viewport(root)
  if (source) {
    if (local?.sourceSelectionStart != null) source.setSelectionRange(local.sourceSelectionStart, local.sourceSelectionEnd ?? local.sourceSelectionStart)
    source.scrollTop = local?.sourceScrollTop ?? progress.scroll_ratio * Math.max(0,source.scrollHeight-source.clientHeight)
    return
  }
  if (local?.richSelectionStart !== undefined) {
    richEditor(root)?.commands.setTextSelection({ from:local.richSelectionStart, to:local.richSelectionEnd ?? local.richSelectionStart })
  }
  const list = blocks(root)
  let target = progress.anchor_id ? root.querySelector<HTMLElement>('[data-note-anchor="'+CSS.escape(progress.anchor_id)+'"]') : null
  if (target?.hidden) target=target.nextElementSibling as HTMLElement | null
  if (!target && local?.section) {
    const heading = list.filter(el => /^H[1-6]$/.test(el.tagName))[local.section-1]
    if (heading) target = list[list.indexOf(heading) + (local.sectionOffset ?? 0)]
  }
  target ??= list[progress.paragraph_index]
  if (target && progress.scroll_ratio > 0 && progress.scroll_ratio < 1 && (local?.blockFraction != null || progress.paragraph_index > 0 || progress.anchor_id)) {
    const rect = target.getBoundingClientRect()
    scroller.scrollTop += rect.top + rect.height * (local?.blockFraction ?? 0) - scroller.getBoundingClientRect().top - 105
  } else scroller.scrollTop = progress.scroll_ratio * Math.max(0,scroller.scrollHeight-scroller.clientHeight)
}

/**
 * id 为页面标识，active 指示是否可读，mode 是编辑模式，sheet 是当前窗格纸面，offer 负责他端跳转提示。
 * deferVisit 表示仅恢复布局，不主动增加计数。无返回值。回访先读后写，同一次真实打开只累计一次。网络异常不抢焦点、不阻断编辑、不回放过期记录。
 */
export function useReadingPosition(id:string, active:boolean, mode:Mode, sheet:PageRef, offer:(other:ReadingProgress|null)=>void, deferVisit=false) {
  const counted = useRef(false)
  const refresh = useRef<() => void>(() => {})
  const writes = useRef(Promise.resolve())
  useLiveEvent(message => {
    if (message.type === 'notes.changed' || message.type === 'reset') refresh.current()
  })
  useEffect(() => {
    const root = sheet.current
    if (!active || !root) return
    const client = getReadingClientId()
    const scope = offlineScope()
    const key = scope + ':' + id
    let disposed = false, ready = false, stopped = false, touched = false, dirty = false
    let generation = -1, frame = 0
    let timer:ReturnType<typeof setTimeout> | undefined
    const explicit = hasSearchLocation(id)
    /** 终止本次打开的本机记录，event 为可选隐私事件，无返回值，清理失败不影响正文。 */
    function stop(event?:Event) {
      const target = (event as CustomEvent | undefined)?.detail
      if (target && target!==id) return
      stopped = true
      clearTimeout(timer)
      removeLocalPositions(scope,id)
      offer(null)
    }
    /** 读取服务端隐私设置与进度，无参数，返回 Promise<void>。同步刷新只更新提示，不修改正在操作的光标。 */
    async function load() {
      try {
        const view = await readingApi.getProgress(id,client)
        if (disposed || stopped || !root) return
        if (!view.tracking_enabled || (generation !== -1 && generation!==view.clear_epoch)) return stop()
        const other = view.others?.[0]
        if (ready) {
          if (counted.current && !view.self && !dirty) stop()
          else if (other && view.self && other.last_visited_at > view.self.last_visited_at) offer(other)
          return
        }
        generation = view.clear_epoch
        const previous = scope ? loadLocalNotePosition(key) : null
        if (previous && previous.clearEpoch !== generation) removeLocalPositions(scope,id)
        const local = previous?.clearEpoch === generation && (view.self || counted.current) ? previous : null
        const best = view.self || other
        const fallback = local?.richScrollRatio != null && mode!=='source' ? {
          scroll_ratio:local.richScrollRatio, paragraph_index:local.paragraphIndex ?? 0, anchor_id:local.anchorId,
        } : best ?? {scroll_ratio:0,paragraph_index:0}
        if (other && view.self && other.last_visited_at > view.self.last_visited_at && other.scroll_ratio > 0.05) offer(other)
        /** 等待异步块编辑器及隐藏窗格可见后定位，无参数，无返回值。用户已经开始操作时不抢回位置。 */
        function restore() {
          if (disposed || stopped || ready || !root) return
          if (!root.getClientRects().length || (mode==='edit' && !richEditor(root))) return
          if (!explicit && !touched && !hasSearchLocation(id) && !root.closest('.note-writing')) jumpToProgress(root,fallback,local)
          ready = true
          resize.disconnect()
          mutation?.disconnect()
          if (!counted.current && (!deferVisit || touched)) {
            counted.current = true
            persist(true)
          }
        }
        resize.disconnect()
        resize = new ResizeObserver(restore)
        resize.observe(root)
        mutation = new MutationObserver(restore)
        mutation.observe(root,{subtree:true,childList:true})
        frame = requestAnimationFrame(restore)
      } catch { /* 断网时不根据未经核对的隐私代次回放历史。 */ }
    }
    /** 上报 count（boolean，是否真实打开）和当前窗格位置，无返回值。请求按序完成，旧写入不得倒退进度。 */
    function persist(count:boolean) {
      if (!ready || stopped || !root || scope!==offlineScope() || !root.getClientRects().length) return
      dirty = false
      const {local,progress} = capture(root,mode)
      if (scope) saveLocalNotePosition(key,{...local,clearEpoch:generation})
      writes.current = writes.current.then(async () => {
        if (stopped || scope!==offlineScope()) return
        const result = await readingApi.recordVisit(id,{ ...progress, client_id:client,client_label:getReadingClientLabel(),count_visit:count,clear_epoch:generation })
        if (!result.progress && !disposed) stop()
      }).catch(() => {})
    }
    /** 接受 event（滚动、选择或输入事件），无返回值。仅对当前窗格防抖写入，不让另一栏或专注切换污染位置。 */
    function changed(event:Event) {
      if (!root || stopped || !root.getClientRects().length || root.closest('[inert],.note-writing')) return
      if (event.type==='scroll' && event.target!==viewport(root) && event.target!==root.querySelector('.note-source')) return
      if (event.type==='selectionchange' && !root.contains(document.activeElement)) return
      if (event.type==='pointerdown' || event.type==='keydown' || event.type==='wheel' || event.type==='touchstart') touched=true
      if (!ready || (deferVisit && !touched)) return
      if (!counted.current) {
        counted.current=true
        persist(true)
      }
      dirty = true
      clearTimeout(timer)
      timer = setTimeout(flush,350)
    }
    /** 立即保存末次变更，无参数，无返回值。页面关闭时只同步写本机光标，不等待网络。 */
    function flush() {
      clearTimeout(timer)
      if (dirty) persist(false)
    }
    let resize = new ResizeObserver(() => {})
    let mutation:MutationObserver | undefined
    refresh.current = load
    void load()
    window.addEventListener(privacyEvent,stop)
    window.addEventListener('online',load)
    window.addEventListener('pagehide',flush)
    window.addEventListener('scroll',changed,true)
    document.addEventListener('selectionchange',changed)
    for (const type of ['input','select','pointerdown','keydown','keyup','wheel','touchstart']) root.addEventListener(type,changed)
    return () => {
      flush()
      disposed = true
      refresh.current=()=>{}
      resize.disconnect()
      mutation?.disconnect()
      cancelAnimationFrame(frame)
      window.removeEventListener(privacyEvent,stop)
      window.removeEventListener('online',load)
      window.removeEventListener('pagehide',flush)
      window.removeEventListener('scroll',changed,true)
      document.removeEventListener('selectionchange',changed)
      for (const type of ['input','select','pointerdown','keydown','keyup','wheel','touchstart']) root.removeEventListener(type,changed)
    }
  },[active,id,mode,offer,sheet,deferVisit])
}
