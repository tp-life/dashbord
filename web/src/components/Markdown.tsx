import { lazyComponent } from '../ui/lazyComponent'

export type MarkdownProps = {
  text: string
  /** Panel and card size instead of the note size. */
  compact?: boolean
  className?: string
  onRelativeLink?: (href: string) => void
}

/**
 * Read-only Markdown (AI answers, cards, READMEs) in the same look as note previews. The renderer (marked,
 * DOMPurify, highlight.js) loads on first use; until then the text shows as it is.
 */
export const Markdown = lazyComponent<MarkdownProps>(
  () => import('./MarkdownView').then((m) => m.MarkdownView),
  ({ text, compact = true, className = '' }) => (
    <div className={`note-prose min-w-0 whitespace-pre-wrap ${compact ? 'is-compact' : ''} ${className}`}>{text}</div>
  ),
)
