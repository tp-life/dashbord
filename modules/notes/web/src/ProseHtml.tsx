import { memo, useLayoutEffect, useRef, useState, type MouseEventHandler, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import { MermaidFigure } from './diagram/MermaidFigure'

/** Re-rendering must not touch the injected DOM: the diagrams live inside it. */
const RawHtml = memo(function RawHtml({ html, className, innerRef }: { html: string; className: string; innerRef: RefObject<HTMLDivElement | null> }) {
  return <div ref={innerRef} className={className} dangerouslySetInnerHTML={{ __html: html }} />
})

const HOST = 'data-mermaid-host'

/** Output of `renderMarkdown`, with its Mermaid code blocks drawn as diagrams wherever they are nested. */
export function ProseHtml({
  html,
  className = 'note-prose',
  noteTheme,
  onClick,
}: {
  html: string
  className?: string
  noteTheme?: string
  onClick?: MouseEventHandler<HTMLDivElement>
}) {
  const ref = useRef<HTMLDivElement | null>(null)
  const [hosts, setHosts] = useState<{ el: HTMLElement; code: string }[]>([])

  useLayoutEffect(() => {
    const root = ref.current
    if (!root) return
    for (const codeEl of root.querySelectorAll('pre > code.language-mermaid')) {
      if (codeEl.closest(`[${HOST}]`)) continue // the source shown by a diagram that failed
      const host = document.createElement('div')
      host.setAttribute(HOST, codeEl.textContent || '')
      codeEl.parentElement!.replaceWith(host)
    }
    const found = [...root.querySelectorAll<HTMLElement>(`[${HOST}]`)].map((el) => ({ el, code: el.getAttribute(HOST) || '' }))
    setHosts((prev) => (prev.length || found.length ? found : prev))
  }, [html])

  return (
    <div onClick={onClick}>
      <RawHtml html={html} className={className} innerRef={ref} />
      {hosts.map((h, i) => createPortal(<MermaidFigure code={h.code} noteTheme={noteTheme} />, h.el, String(i)))}
    </div>
  )
}
