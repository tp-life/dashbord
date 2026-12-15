// Where each article was left, kept in this browser only: not synced (like the book typography, it
// is cheap to lose, and a phone and a desktop lay the same article out differently).

const KEY = 'dashbord_rss_positions'
const MAX = 300

interface Position {
  /** Top-level block of the body at the top of the view, and how far into it (0–1). */
  block: number
  into: number
  at: number
}

function load(): Record<string, Position> {
  try {
    return JSON.parse(localStorage.getItem(KEY) || '{}')
  } catch {
    return {}
  }
}

function save(all: Record<string, Position>) {
  const ids = Object.keys(all)
  if (ids.length > MAX) {
    ids.sort((a, b) => all[a].at - all[b].at)
    for (const id of ids.slice(0, ids.length - MAX)) delete all[id]
  }
  try {
    localStorage.setItem(KEY, JSON.stringify(all))
  } catch {
    // ignore
  }
}

/** Remembers the place; the beginning and the end of an article are not worth coming back to. */
export function savePosition(key: string, scroller: HTMLElement, body: HTMLElement) {
  const all = load()
  const top = scroller.getBoundingClientRect().top
  const started = scroller.scrollTop > scroller.clientHeight * 0.6
  const finished = scroller.scrollTop + scroller.clientHeight >= scroller.scrollHeight - 160
  const blocks = Array.from(body.children)
  const i = blocks.findIndex((el) => el.getBoundingClientRect().bottom > top)
  if (!started || finished || i < 0) {
    if (!(key in all)) return
    delete all[key]
    return save(all)
  }
  const r = blocks[i].getBoundingClientRect()
  all[key] = { block: i, into: Math.min(1, Math.max(0, (top - r.top) / Math.max(1, r.height))), at: Date.now() }
  save(all)
}

/**
 * Scrolls back to the remembered place. Images above it may still be loading, so it is kept in
 * place until they have, or until the reader scrolls. Returns a stop function, null when there is
 * nothing to restore.
 */
export function restorePosition(key: string, scroller: HTMLElement, body: HTMLElement): (() => void) | null {
  const p = load()[key]
  const el = p && (body.children[p.block] as HTMLElement | undefined)
  if (!el) return null
  const apply = () => {
    const r = el.getBoundingClientRect()
    scroller.scrollTop += r.top + r.height * p.into - scroller.getBoundingClientRect().top
  }
  apply()
  const events = ['wheel', 'touchstart', 'pointerdown', 'keydown'] as const
  const ro = new ResizeObserver(apply)
  const stop = () => {
    ro.disconnect()
    window.clearTimeout(timer)
    for (const t of events) window.removeEventListener(t, stop, true)
  }
  const timer = window.setTimeout(stop, 5000)
  ro.observe(body)
  for (const t of events) window.addEventListener(t, stop, { capture: true, passive: true })
  return stop
}
