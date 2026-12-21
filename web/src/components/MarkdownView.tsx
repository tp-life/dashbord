import { useMemo } from 'react'
import { renderMarkdown } from '@workbench-modules/notes/markdown'
import { ProseHtml } from '@workbench-modules/notes/ProseHtml'

/**
 * Read-only Markdown (AI answers, cards, READMEs) in the same look as note previews. Links open in
 * a new tab; relative ones go to `onRelativeLink`, because the panel has no page for them.
 */
export function MarkdownView({
  text,
  compact = true,
  className = '',
  onRelativeLink,
}: {
  text: string
  /** Panel and card size instead of the note size. */
  compact?: boolean
  className?: string
  onRelativeLink?: (href: string) => void
}) {
  const html = useMemo(() => renderMarkdown(text || ''), [text])
  return (
    <ProseHtml
      html={html}
      className={`note-prose ui-code-editor min-w-0 ${compact ? 'is-compact' : ''} ${className}`}
      onClick={(e) => {
        const a = (e.target as HTMLElement).closest('a[href]')
        if (!a) return
        e.preventDefault()
        const href = a.getAttribute('href') || ''
        if (/^(https?:|mailto:)/i.test(href)) window.open(href, '_blank', 'noopener,noreferrer')
        else if (href && !href.startsWith('#')) onRelativeLink?.(href)
      }}
    />
  )
}
