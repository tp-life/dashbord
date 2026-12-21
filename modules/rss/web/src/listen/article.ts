import type { SpeechAnchor, SpeechSource, Utterance } from './narrator'
import { blockAt, blockUtterances, clearListenHighlight, collectBlocks, firstVisibleBlock, showListenHighlight, type DomBlock } from './dom'
import { blockPause, speakable } from './text'

/**
 * Reads an article body: from the paragraph at the top of the view (or the title, when the
 * article has not been scrolled), following along by scrolling gently when the voice moves
 * below the fold — unless the reader has just scrolled somewhere themselves. The paragraphs are
 * collected up front, so it can finish the article after the page is gone.
 */
export function articleSource(opts: { key: string; title: string; byline?: string; body: HTMLElement; scroller: HTMLElement | null; from?: Range; resume?: SpeechAnchor }): SpeechSource {
  const { body, scroller } = opts
  let blocks: DomBlock[] = []
  let i = -1
  let head: Utterance | null = null
  let following = true
  let userScrolledAt = 0
  let autoScrolling = 0
  const onScroll = () => {
    if (Date.now() - autoScrolling > 600) userScrolledAt = Date.now()
  }
  scroller?.addEventListener('scroll', onScroll, { passive: true })

  const hooks = {
    enter: (range: Range | null, block: Element) => {
      if (!following) return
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
    at: (_: Range | null, block: Element, text: string) => ({ locator: String(blocks.findIndex((b) => b.el === block)), text }),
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

  /** Finds the paragraphs and where to begin among them. */
  const locate = (resume?: SpeechAnchor) => {
    blocks = collectBlocks(body)
    head = null
    if (resume && Number(resume.locator) >= 0) {
      i = Number(resume.locator)
      return
    }
    if (from) {
      const k = blockAt(blocks, from)
      if (k >= 0) {
        i = k
        return
      }
      from = undefined
    }
    const atTop = !!resume || !scroller || scroller.scrollTop < 40
    i = atTop ? 0 : firstVisibleBlock(blocks, scroller!.getBoundingClientRect().top)
    if (atTop) {
      // Like a person would: the title first, then a breath.
      const title = [opts.title, opts.byline].filter(Boolean).join('。')
      const t = speakable(title)
      if (t)
        head = {
          text: t,
          pauseAfter: blockPause('heading'),
          where: '标题',
          enter: () => (!following || body.isConnected ? undefined : false),
          leave: hooks.leave,
          at: () => ({ locator: '-1', text: title }),
        }
    }
  }
  locate(opts.resume)

  return {
    key: opts.key,
    title: opts.title,
    async next(): Promise<Utterance[]> {
      if (i < 0) locate()
      const first = head
      head = null
      return first ? [first, ...nextBlocks()] : nextBlocks()
    },
    reset() {
      i = -1
      from = undefined
    },
    follow(on) {
      following = on
      if (!on) clearListenHighlight(body.ownerDocument)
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
