// Click / tap on the left or right side of a book page turns it, without getting in the way of
// selecting text: a press only counts when it is short, does not move, and neither starts with nor
// leaves a selection or an open popup.

export type TapSide = 'left' | 'right'

const EDGE = 0.3
const MAX_PRESS_MS = 400
/** Mouse clicks on text wait this long: a second click means a word is being selected. */
const DOUBLE_CLICK_MS = 220
/** Taps wait for foliate's own touchend handling (it settles the page on the next frame). */
const TOUCH_MS = 50

const INTERACTIVE = 'a[href],button,input,select,textarea,label,summary,audio,video,[contenteditable],[role="button"],[role="doc-noteref"]'

/** Whether the point is on a character or the gap above / below it: double-clicking there selects a word. */
function onText(doc: Document, x: number, y: number): boolean {
  let node: Node | null = null
  let offset = 0
  const d = doc as Document & { caretPositionFromPoint?: (x: number, y: number) => { offsetNode: Node; offset: number } | null }
  if (d.caretPositionFromPoint) {
    const p = d.caretPositionFromPoint(x, y)
    node = p?.offsetNode ?? null
    offset = p?.offset ?? 0
  } else if (doc.caretRangeFromPoint) {
    const r = doc.caretRangeFromPoint(x, y)
    node = r?.startContainer ?? null
    offset = r?.startOffset ?? 0
  }
  if (!node || node.nodeType !== 3) return false
  const len = (node.nodeValue || '').length
  const range = doc.createRange()
  range.setStart(node, Math.max(0, offset - 1))
  range.setEnd(node, Math.min(len, offset + 1))
  return Array.from(range.getClientRects()).some((r) => x >= r.left - 2 && x <= r.right + 2 && y >= r.top - r.height * 0.6 && y <= r.bottom + r.height * 0.6)
}

const hasSelection = (doc: Document) => {
  const s = doc.getSelection()
  return !!s && !s.isCollapsed && !!s.toString().trim()
}

export class TapTurner {
  private down: { x: number; y: number; t: number; touch: boolean } | null = null
  private timer = 0

  constructor(
    private host: HTMLElement,
    private opts: {
      enabled: () => boolean
      /** A selection or popup is open: the press only closes it. */
      busy: () => boolean
      onTap: (side: TapSide) => void
    },
  ) {}

  /** Watches a book document (or the element around it); offset maps its coordinates to the viewport. */
  attach(target: Document | HTMLElement, offset: () => { x: number; y: number } = () => ({ x: 0, y: 0 })) {
    const doc = target.nodeType === 9 ? (target as Document) : (target as HTMLElement).ownerDocument
    // Capture: the state before the press, ahead of the listeners that close popups on pointerdown.
    target.addEventListener(
      'pointerdown',
      (ev) => {
        const e = ev as PointerEvent
        this.cancel()
        if (!this.opts.enabled() || !e.isPrimary || e.button !== 0 || this.opts.busy() || hasSelection(doc)) return
        this.down = { x: e.clientX, y: e.clientY, t: Date.now(), touch: e.pointerType !== 'mouse' }
      },
      true,
    )
    target.addEventListener('pointercancel', () => this.cancel(), true)
    target.addEventListener('click', (ev) => {
      const e = ev as MouseEvent
      const d = this.down
      this.down = null
      if (!d || e.detail > 1 || e.defaultPrevented || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return
      if (Date.now() - d.t > MAX_PRESS_MS || Math.hypot(e.clientX - d.x, e.clientY - d.y) > (d.touch ? 10 : 6)) return
      if ((e.target as Element | null)?.closest?.(INTERACTIVE) || hasSelection(doc)) return
      const r = this.host.getBoundingClientRect()
      const at = (e.clientX + offset().x - r.left) / Math.max(1, r.width)
      const side: TapSide | null = at < 0 || at > 1 ? null : at < EDGE ? 'left' : at > 1 - EDGE ? 'right' : null
      if (!side) return
      // Always deferred, so a highlight under the pointer can still claim the click (cancel()).
      const wait = d.touch ? TOUCH_MS : onText(doc, e.clientX, e.clientY) ? DOUBLE_CLICK_MS : 0
      this.timer = window.setTimeout(() => {
        if (!hasSelection(doc)) this.opts.onTap(side)
      }, wait)
    })
  }

  /** Drops the press in progress and a tap still waiting. */
  cancel() {
    this.down = null
    window.clearTimeout(this.timer)
  }
}
