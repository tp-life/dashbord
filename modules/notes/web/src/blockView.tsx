import { Component, useMemo, type ReactNode } from 'react'
import type { BlockSlotContribution } from '@workbench/sdk'
import { rawFromAttrs, rawObject, type RawAttrs } from './blockHtml'

/*
 * Rendering of contributed note blocks (notes.content.block), shared by the editor's node views and
 * the read-only preview. No TipTap here: the preview loads without the editor.
 */

class BlockBoundary extends Component<{ fallback: ReactNode; children: ReactNode }, { failed: boolean }> {
  state = { failed: false }
  static getDerivedStateFromError() {
    return { failed: true }
  }
  componentDidCatch(err: unknown) {
    console.error('[notes] embedded block failed to render', err)
  }
  render() {
    return this.state.failed ? this.props.fallback : this.props.children
  }
}

/** Neutral stand-in for a block that cannot render (its module is off or missing, or it failed). */
export function BlockPlaceholder({ text }: { text: string }) {
  return <div className="my-2 rounded-xl border border-dashed border-hairline bg-surface px-4 py-2.5 text-[12.5px] text-muted">{text}</div>
}

/** Placeholder text of an unowned block: its contribution's fallbackText, else its data attribute. */
export function placeholderText(raw: RawAttrs, c?: BlockSlotContribution, attrs?: any): string {
  if (c && attrs && c.fallbackText) {
    try {
      return c.fallbackText(attrs)
    } catch {
      // fall through
    }
  }
  const lead = raw.find(([k]) => k.startsWith('data-'))
  return lead ? `内嵌区块 ${lead[0].replace(/^data-/, '')}${lead[1] ? ` · ${lead[1].slice(0, 40)}` : ''}（对应模块未开启，内容已原样保留）` : '内嵌区块（内容已原样保留）'
}

/** Renders a contributed block (editor node view and read-only preview alike). */
export function ContributedBlock({
  c,
  raw,
  editable,
  meta,
  onUpdateRaw,
  onRemove,
}: {
  c: BlockSlotContribution
  raw: RawAttrs
  editable: boolean
  meta?: Record<string, any>
  onUpdateRaw?: (raw: RawAttrs) => void
  onRemove?: () => void
}) {
  const attrs = useMemo(() => {
    try {
      return c.parseAttrs(rawObject(raw))
    } catch {
      return null
    }
  }, [c, raw])
  const fallback = <BlockPlaceholder text={placeholderText(raw, c, attrs)} />
  if (!attrs) return fallback
  const Render = c.render
  return (
    <BlockBoundary fallback={fallback}>
      <Render
        attrs={attrs}
        editable={editable}
        meta={meta}
        onUpdateAttrs={editable && onUpdateRaw ? (patch) => onUpdateRaw(rawFromAttrs(c, { ...attrs, ...patch })) : undefined}
        onRemove={editable ? onRemove : undefined}
      />
    </BlockBoundary>
  )
}

