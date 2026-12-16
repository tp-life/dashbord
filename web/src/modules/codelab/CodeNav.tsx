import { useCallback, useEffect, useRef, useState, type MouseEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { BookOpenText, CornerDownRight, ExternalLink, ListTree } from 'lucide-react'
import { highlightLines, languageOfPath } from '../../components/highlightLines'
import { MOD_LABEL } from '../../ui/platform'
import { codelabApi, type NavInfo } from './api'

/** One identifier in the code: line from 1, column in UTF-16 units from 0. */
export interface CodePos {
  file: string
  line: number
  col: number
  name: string
}

const HOVER_DELAY = 350
const HOVER_LINGER = 220

/**
 * Navigation on top of a read-only CodeEditor: a card with signature and documentation on hover (or
 * tap), and ⌘/Ctrl + click to the definition. Its own state, so hovering does not redraw the code.
 */
export function CodeNav({
  repoId,
  file,
  enabled,
  onJump,
  onReferences,
  notify,
  children,
}: {
  repoId: string
  file: string
  enabled: boolean
  onJump: (from: CodePos, path: string, line: number) => void
  onReferences: (pos: CodePos) => void
  notify: (msg: string, err?: boolean) => void
  children: ReactNode
}) {
  const rootRef = useRef<HTMLDivElement | null>(null)
  const [card, setCard] = useState<{ pos: CodePos; info: NavInfo; rect: DOMRect } | null>(null)
  const timer = useRef(0)
  const seq = useRef(0)
  const hovered = useRef<Element | null>(null)
  const touch = useRef(false) // the last press came from a finger: there is no hovering then

  const close = useCallback(() => {
    seq.current++
    window.clearTimeout(timer.current)
    hovered.current = null
    setCard(null)
  }, [])
  useEffect(() => close, [file, close])

  // The pointer turns into a link while the modifier is held.
  useEffect(() => {
    const set = (on: boolean) => rootRef.current?.toggleAttribute('data-linking', on)
    const key = (e: KeyboardEvent) => {
      set(e.ctrlKey || e.metaKey)
      if (e.key === 'Escape') close()
    }
    const off = () => set(false)
    window.addEventListener('keydown', key)
    window.addEventListener('keyup', key)
    window.addEventListener('blur', off)
    return () => {
      window.removeEventListener('keydown', key)
      window.removeEventListener('keyup', key)
      window.removeEventListener('blur', off)
    }
  }, [close])

  const identAt = (target: EventTarget): { el: HTMLElement; pos: CodePos } | null => {
    const el = (target as HTMLElement).closest?.<HTMLElement>('[data-c]')
    const row = el?.closest('tr[id^="code-line-"]')
    if (!enabled || !el || !row) return null
    return { el, pos: { file, line: Number(row.id.slice('code-line-'.length)), col: Number(el.dataset.c), name: el.textContent || '' } }
  }

  const follow = (pos: CodePos, info: NavInfo) => {
    close()
    if (info.at_def || info.defs.length > 1) onReferences(pos)
    else if (info.defs.length === 1) onJump(pos, info.defs[0].file, info.defs[0].line)
    else if (info.url) window.open(info.url, '_blank', 'noopener,noreferrer')
    else notify(info.external ? `${pos.name} 来自语言自带的库，没有可以打开的源码` : `没有找到 ${pos.name} 的定义，可能来自没有下载的依赖`, true)
  }

  const show = (hit: { el: HTMLElement; pos: CodePos }, delay: number) => {
    window.clearTimeout(timer.current)
    hovered.current = hit.el
    const mine = ++seq.current
    timer.current = window.setTimeout(() => {
      codelabApi
        .navInfo(repoId, hit.pos)
        .then((info) => {
          if (mine !== seq.current) return
          // The line may have been redrawn meanwhile, when its exact colours arrived.
          const el = hit.el.isConnected ? hit.el : rootRef.current?.querySelector(`#code-line-${hit.pos.line} [data-c="${hit.pos.col}"]`)
          setCard(info.found && el ? { pos: hit.pos, info, rect: el.getBoundingClientRect() } : null)
        })
        .catch(() => {})
    }, delay)
  }
  const leave = () => {
    window.clearTimeout(timer.current)
    seq.current++
    hovered.current = null
    timer.current = window.setTimeout(() => setCard(null), HOVER_LINGER)
  }

  const onClick = (e: MouseEvent) => {
    const hit = identAt(e.target)
    if (!hit) return
    if (e.ctrlKey || e.metaKey) {
      e.preventDefault()
      codelabApi
        .navInfo(repoId, hit.pos)
        .then((info) => follow(hit.pos, info))
        .catch((err: unknown) => notify(err instanceof Error ? err.message : '跳转失败', true))
    } else if (touch.current) show(hit, 0)
  }

  return (
    <div
      ref={rootRef}
      className="code-nav h-full"
      onClick={onClick}
      onPointerDownCapture={(e) => {
        touch.current = e.pointerType !== 'mouse'
      }}
      onPointerOver={(e) => {
        if (e.buttons || e.pointerType !== 'mouse') return
        const hit = identAt(e.target)
        if (hit && hit.el !== hovered.current) show(hit, HOVER_DELAY)
        else if (!hit && hovered.current) leave()
      }}
      onPointerLeave={(e) => e.pointerType === 'mouse' && leave()}
      onMouseDown={() => setCard(null)}
      onScrollCapture={() => card && close()}
    >
      {children}
      {card && (
        <HoverCard
          {...card}
          onEnter={() => window.clearTimeout(timer.current)}
          onLeave={leave}
          onFollow={() => follow(card.pos, card.info)}
          onReferences={() => {
            close()
            onReferences(card.pos)
          }}
        />
      )}
    </div>
  )
}

function HoverCard({
  pos,
  info,
  rect,
  onEnter,
  onLeave,
  onFollow,
  onReferences,
}: {
  pos: CodePos
  info: NavInfo
  rect: DOMRect
  onEnter: () => void
  onLeave: () => void
  onFollow: () => void
  onReferences: () => void
}) {
  const def = info.defs[0]
  const above = rect.top > window.innerHeight * 0.45
  const width = Math.min(520, window.innerWidth - 16)
  const btn = 'ui-btn ui-btn-sm h-6 px-2 text-[11px]'
  return createPortal(
    <div
      role="tooltip"
      onMouseEnter={onEnter}
      onMouseLeave={onLeave}
      onMouseDown={(e) => e.stopPropagation()}
      onClick={(e) => e.stopPropagation()}
      onPointerOver={(e) => e.stopPropagation()}
      style={{
        width,
        left: Math.max(8, Math.min(rect.left, window.innerWidth - width - 8)),
        ...(above ? { bottom: window.innerHeight - rect.top + 4 } : { top: rect.bottom + 4 }),
      }}
      className="fixed z-[900] overflow-hidden rounded-lg border border-hairline bg-canvas text-[12px] shadow-lg"
    >
      {info.signature && (
        <pre
          className="ui-code-editor max-h-40 overflow-auto whitespace-pre-wrap break-words border-b border-hairline-soft px-3 py-2 font-mono text-[12px] text-ink"
          dangerouslySetInnerHTML={{ __html: highlightLines(info.signature, languageOfPath(pos.file)).join('\n') }}
        />
      )}
      {info.doc && <div className="max-h-40 overflow-auto whitespace-pre-wrap px-3 py-2 leading-relaxed text-body">{info.doc}</div>}
      <div className="flex items-center gap-1.5 bg-surface/60 px-2 py-1.5">
        {def && !info.at_def && (
          <button type="button" onClick={onFollow} title={`${MOD_LABEL} + 点击`} className={btn}>
            <CornerDownRight className="h-3 w-3" />
            定义
          </button>
        )}
        {!info.external && (
          <button type="button" onClick={onReferences} className={btn}>
            <ListTree className="h-3 w-3" />
            引用
          </button>
        )}
        {info.url && (
          <a href={info.url} target="_blank" rel="noopener noreferrer" className={btn}>
            <BookOpenText className="h-3 w-3" />
            文档
            <ExternalLink className="h-3 w-3" />
          </a>
        )}
        <span className="ml-auto truncate font-mono text-[11px] text-muted">{def ? `${def.file}:${def.line}` : info.external ? '外部库' : ''}</span>
      </div>
    </div>,
    document.body,
  )
}
