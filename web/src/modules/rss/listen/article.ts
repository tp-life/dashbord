import type { SpeechSource, Utterance } from './narrator'
import { blockAt, blockUtterances, clearListenHighlight, collectBlocks, firstVisibleBlock, showListenHighlight, type DomBlock } from './dom'
import { blockPause, speakable } from './text'

/**
 * Reads an article body: from the paragraph at the top of the view (or the title, when the
 * article has not been scrolled), following along by scrolling gently when the voice moves
 * below the fold — unless the reader has just scrolled somewhere themselves.
 */
export function articleSource(opts: { key: string; title: string; byline?: string; body: HTMLElement; scroller: HTMLElement | null; from?: Range }): SpeechSource {
  const { body, scroller } = opts
  let blocks: DomBlock[] = []
  let i = -1
  let userScrolledAt = 0
  let autoScrolling = 0
  const onScroll = () => {
    if (Date.now() - autoScrolling > 600) userScrolledAt = Date.now()
  }
  scroller?.addEventListener('scroll', onScroll, { passive: true })

  const hooks = {
    enter: (range: Range | null, block: Element) => {
      if (!block.isConnected) return false
      showListenHighlight(range)
      // Follow the voice, but never fight a reader who is looking elsewhere.
      if (scroller && Date.now() - userScrolledAt > 6000) {
        const r = (range || block).getBoundingClientRect()
        const v = scroller.getBoundingClientRect()
        if (r.top < v.top + 40 || r.bottom > v.bottom - 90) {
          autoScrolling = Date.now()
          scroller.scrollTo({ top: scroller.scrollTop + r.top - v.top - v.height * 0.28, behavior: 'smooth' })
        }
      }
    },
    leave: () => clearListenHighlight(body.ownerDocument),
  }

  // Several blocks per pull so a run of one-line paragraphs doesn't stall.
  let from: Range | undefined = opts.from
  const nextBlocks = (): Utterance[] => {
    const out: Utterance[] = []
    if (from && i < blocks.length) {
      out.push(...blockUtterances(blocks[i++], hooks, undefined, from))
      from = undefined
    }
    while (i < blocks.length && out.length < 6) out.push(...blockUtterances(blocks[i++], hooks))
    return out
  }

  return {
    key: opts.key,
    title: opts.title,
    async next(): Promise<Utterance[]> {
      if (i < 0) {
        blocks = collectBlocks(body)
        if (from) {
          const k = blockAt(blocks, from)
          if (k >= 0) {
            i = k
            return nextBlocks()
          }
          from = undefined
        }
        const top = scroller ? scroller.getBoundingClientRect().top : 0
        const atTop = !scroller || scroller.scrollTop < 40
        i = atTop ? 0 : firstVisibleBlock(blocks, top)
        if (atTop) {
          // Like a person would: the title first, then a breath.
          const head = [opts.title, opts.byline].filter(Boolean).join('。')
          const t = speakable(head)
          if (t) return [{ text: t, pauseAfter: blockPause('heading'), where: '标题', enter: () => (body.isConnected ? undefined : false), leave: hooks.leave }, ...nextBlocks()]
        }
      }
      return nextBlocks()
    },
    reset() {
      i = -1
      from = undefined
    },
    dispose() {
      scroller?.removeEventListener('scroll', onScroll)
      clearListenHighlight(body.ownerDocument)
    },
  }
}

// 从这里听 in the selection toolbar: the open article reader registers how to start from a range.
let fromHere: ((r: Range) => boolean) | null = null

export function registerListenFromHere(fn: ((r: Range) => boolean) | null) {
  fromHere = fn
}

/** Starts 听书 at the current text selection; false when it is not inside an open article. */
export function listenFromSelection(range?: Range): boolean {
  if (!fromHere) return false
  const s = window.getSelection()
  const r = range || (s && s.rangeCount ? s.getRangeAt(0).cloneRange() : null)
  return r ? fromHere(r) : false
}

export const canListenFromSelection = () => !!fromHere
