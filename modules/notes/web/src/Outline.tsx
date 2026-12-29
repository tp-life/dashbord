import { useEffect, useRef, useState, type RefObject } from 'react'
import { useEscape } from '@workbench/ui'
import { ListTree } from 'lucide-react'

/** 从渲染后的标题构建大纲，普通模式按空间停靠，专注模式只在工具栏按需展开。 */

interface Heading {
  level: number
  text: string
}

const HEADINGS = '.note-prose :is(h1, h2, h3, h4)'
const PINNED_WIDTH = 190

/** 读取 root（HTMLElement | null，正文容器）下的非空标题。返回 HTMLElement 数组，未挂载时返回空数组。 */
function headingEls(root: HTMLElement | null): HTMLElement[] {
  return Array.from(root?.querySelectorAll<HTMLElement>(HEADINGS) || []).filter((h) => h.textContent?.trim())
}

/**
 * 根据 frame、sheet（容器与正文的 RefObject）、rev（内容版本）及 compact（boolean，强制浮层）展示章节导航。
 * 返回常驻大纲、浮层入口或空节点。编辑器尚未加载或标题已删除时安全跳过。
 */
export function Outline({ frame, sheet, rev, compact = false }: { compact?: boolean; frame: RefObject<HTMLElement | null>; sheet: RefObject<HTMLElement | null>; rev: unknown }) {
  const [items, setItems] = useState<Heading[]>([])
  const [active, setActive] = useState(0)
  const [roomy, setRoomy] = useState(false)
  const [open, setOpen] = useState(false)
  const popRef = useRef<HTMLDivElement | null>(null)

  // 编辑器异步挂载并独立渲染，观察正文变化比猜测其就绪时间更可靠。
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
    if (!f || !s || compact) return
    const measure = () => setRoomy(f.getBoundingClientRect().right - s.getBoundingClientRect().right >= PINNED_WIDTH + 16)
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(f)
    ro.observe(s)
    return () => ro.disconnect()
  }, [frame, sheet, compact])

  useEffect(() => {
    if (!items.length) return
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

  useEscape(open, () => {
    setOpen(false)
    popRef.current?.querySelector('button')?.focus({ preventScroll: true })
  })
  useEffect(() => {
    if (!open) return
    const down = (e: MouseEvent) => !popRef.current?.contains(e.target as Node) && setOpen(false)
    window.addEventListener('mousedown', down)
    return () => {
      window.removeEventListener('mousedown', down)
    }
  }, [open])

  if (items.length < (compact ? 1 : 2)) return null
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
                // 只滚动专注容器，避免浏览器同步移动被遮住的普通工作区。
                const behavior = matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth'
                const page = el.closest<HTMLElement>('.note-writing')
                if (page) {
                  const top = page.querySelector('.writing-header')?.getBoundingClientRect().bottom ?? 0
                  page.scrollBy({ top: el.getBoundingClientRect().top - top - 16, behavior })
                } else {
                  el.style.scrollMarginTop = '64px'
                  el.scrollIntoView({ behavior, block: 'start' })
                }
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
  if (roomy && !compact) {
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
    <div className={compact ? '' : 'pointer-events-none absolute inset-y-0 right-1 z-10 sm:right-2'}>
      <div ref={popRef} className={compact ? '' : 'pointer-events-auto sticky top-14 flex flex-col items-end pt-2'}>
        <button type="button" className={compact ? 'ui-icon-btn' : 'ui-icon-btn border border-hairline bg-canvas shadow-xs'} aria-label="大纲" title="大纲" aria-expanded={open} onClick={() => setOpen((v) => !v)}>
          <ListTree className="h-4 w-4" />
        </button>
        {open && (
          <nav aria-label="大纲" className={`ui-pop ui-glass-menu max-h-[60dvh] w-[min(260px,85vw)] overflow-y-auto rounded-lg border border-hairline p-2 shadow-xl ${compact ? 'absolute right-3 top-full' : 'mt-1.5'}`}>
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
