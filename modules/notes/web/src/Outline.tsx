import { useEffect, useRef, useState, type RefObject } from 'react'
import { ListTree } from 'lucide-react'

/*
 * Page outline read from the rendered headings, so it works the same for the editor and the preview.
 * Beside the page when there is room, otherwise behind a button.
 */

interface Heading {
  level: number
  text: string
}

const HEADINGS = '.note-prose :is(h1, h2, h3, h4)'
const PINNED_WIDTH = 190

function headingEls(root: HTMLElement | null): HTMLElement[] {
  return Array.from(root?.querySelectorAll<HTMLElement>(HEADINGS) || []).filter((h) => h.textContent?.trim())
}

/** `frame` is the full-width wrapper, `sheet` the page inside it; `rev` changes with the content. */
export function Outline({ frame, sheet, rev }: { frame: RefObject<HTMLElement | null>; sheet: RefObject<HTMLElement | null>; rev: unknown }) {
  const [items, setItems] = useState<Heading[]>([])
  const [active, setActive] = useState(0)
  const [roomy, setRoomy] = useState(false)
  const [open, setOpen] = useState(false)
  const popRef = useRef<HTMLDivElement | null>(null)

  // The editor loads lazily and re-renders on its own: watch the page rather than guess when it is ready.
  useEffect(() => {
    const root = sheet.current
    if (!root) return
    let t: ReturnType<typeof setTimeout> | undefined
    const read = () => {
      const next = headingEls(root).map((h) => ({ level: Number(h.tagName[1]), text: h.textContent!.trim() }))
      setItems((cur) => (JSON.stringify(cur) === JSON.stringify(next) ? cur : next))
    }
    read()
    const mo = new MutationObserver(() => {
      clearTimeout(t)
      t = setTimeout(read, 250)
    })
    mo.observe(root, { childList: true, subtree: true, characterData: true })
    return () => {
      clearTimeout(t)
      mo.disconnect()
    }
  }, [sheet, rev])

  useEffect(() => {
    const f = frame.current
    const s = sheet.current
    if (!f || !s) return
    const measure = () => setRoomy(f.getBoundingClientRect().right - s.getBoundingClientRect().right >= PINNED_WIDTH + 16)
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(f)
    ro.observe(s)
    return () => ro.disconnect()
  }, [frame, sheet])

  useEffect(() => {
    if (items.length < 2) return
    let raf = 0
    const onScroll = () => {
      cancelAnimationFrame(raf)
      raf = requestAnimationFrame(() => {
        const els = headingEls(sheet.current)
        let cur = 0
        els.forEach((h, i) => {
          if (h.getBoundingClientRect().top < 160) cur = i
        })
        setActive(cur)
      })
    }
    onScroll()
    window.addEventListener('scroll', onScroll, true)
    return () => {
      cancelAnimationFrame(raf)
      window.removeEventListener('scroll', onScroll, true)
    }
  }, [items, sheet])

  useEffect(() => {
    if (!open) return
    const down = (e: MouseEvent) => !popRef.current?.contains(e.target as Node) && setOpen(false)
    const key = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false)
    window.addEventListener('mousedown', down)
    window.addEventListener('keydown', key)
    return () => {
      window.removeEventListener('mousedown', down)
      window.removeEventListener('keydown', key)
    }
  }, [open])

  if (items.length < 2) return null
  const top = Math.min(...items.map((h) => h.level))
  const list = (
    <ul className="relative space-y-0.5 border-l border-hairline">
      {items.map((h, i) => {
        const isActive = i === active
        return (
          <li key={i} className="relative">
            {isActive && <span aria-hidden className="pointer-events-none absolute -left-[1.5px] top-1 bottom-1 w-[2px] rounded-full bg-primary" />}
            <button
              type="button"
              title={h.text}
              aria-current={isActive ? 'location' : undefined}
              onClick={() => {
                setOpen(false)
                const el = headingEls(sheet.current)[i]
                if (!el) return
                el.style.scrollMarginTop = '64px'
                el.scrollIntoView({ behavior: 'smooth', block: 'start' })
              }}
              className={`block w-full truncate rounded-r-md py-1 pr-2 text-left text-[12px] leading-snug transition-colors duration-[var(--duration-fast)] ${
                isActive ? 'bg-primary-soft/60 font-medium text-primary-ink' : 'text-muted hover:bg-surface-strong/55 hover:text-ink'
              }`}
              style={{ paddingLeft: 10 + (h.level - top) * 11 }}
            >
              {h.text}
            </button>
          </li>
        )
      })}
    </ul>
  )
  if (roomy) {
    return (
      <div className="pointer-events-none absolute inset-y-0 right-0" style={{ width: PINNED_WIDTH }}>
        <nav aria-label="大纲" className="pointer-events-auto sticky top-14 max-h-[calc(100dvh-140px)] overflow-y-auto pl-2">
          <div className="mb-2 flex items-center gap-1.5 text-muted-soft">
            <ListTree className="h-3 w-3 shrink-0" strokeWidth={1.9} />
            <span className="ui-eyebrow">大纲</span>
          </div>
          {list}
        </nav>
      </div>
    )
  }
  return (
    <div className="pointer-events-none absolute inset-y-0 right-1 z-10 sm:right-2">
      <div ref={popRef} className="pointer-events-auto sticky top-14 flex flex-col items-end pt-2">
        <button type="button" className="ui-icon-btn border border-hairline bg-canvas shadow-xs" aria-label="大纲" title="大纲" aria-expanded={open} onClick={() => setOpen((v) => !v)}>
          <ListTree className="h-4 w-4" />
        </button>
        {open && (
          <nav aria-label="大纲" className="ui-pop ui-glass-menu mt-1.5 max-h-[60dvh] w-[240px] overflow-y-auto rounded-lg border border-hairline p-2 shadow-xl">
            <div className="mb-1.5 flex items-center gap-1.5 px-1 text-muted-soft">
              <ListTree className="h-3 w-3 shrink-0" strokeWidth={1.9} />
              <span className="ui-eyebrow">大纲</span>
            </div>
            {list}
          </nav>
        )}
      </div>
    </div>
  )
}
