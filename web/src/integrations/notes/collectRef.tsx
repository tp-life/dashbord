import { mergeAttributes, Node, type Editor } from '@tiptap/core'
import { NodeViewWrapper, ReactNodeViewRenderer, type NodeViewProps } from '@tiptap/react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { ExternalLink, Loader2, Pencil, Play, Search, Trash2 } from 'lucide-react'
import { useLiveEvent } from '@workbench/shell'
import { collectApi, fmtDate, hostOf, itemTitle, KIND_META, openCollectItem, type CollectItem } from '@workbench-modules/collect/api'
import { Floating } from '@workbench-modules/notes/rich'

const COLLECT_HTML_RE = /^<div\s+data-collect="([A-Za-z0-9_-]{8,64})"\s*><\/div>$/

/** Embedded collect card: live view of the item (title / excerpt / note / source). */
export function CollectBlockCard({ collectId, onRemove }: { collectId: string; onRemove?: () => void }) {
  const [item, setItem] = useState<CollectItem | null | 'missing'>(null)
  const load = useCallback(() => {
    if (!collectId) return
    collectApi.get(collectId).then(setItem, () => setItem('missing'))
  }, [collectId])
  useEffect(load, [load])
  useLiveEvent((m) => {
    if (m.type === 'collect.changed' || m.type === 'reset') load()
  })

  if (item === null) return <div className="ui-skeleton my-2 h-16 rounded-xl" />
  if (item === 'missing') {
    return (
      <div className="my-2 flex items-center justify-between gap-2 rounded-xl border border-dashed border-hairline bg-surface px-4 py-3 text-[13px] text-muted">
        <span>已失效的收藏（已删除或尚未同步到本机）</span>
        {onRemove && (
          <button type="button" onClick={onRemove} className="ui-btn ui-btn-sm">
            <Trash2 className="h-3 w-3" /> 移除块
          </button>
        )}
      </div>
    )
  }
  const M = KIND_META[item.kind]
  const cover = item.meta?.cover as string | undefined
  const site = item.source_label || item.meta?.site || hostOf(item.url)
  return (
    <div className="relative my-2 flex gap-3 overflow-hidden rounded-xl border border-hairline bg-canvas p-3 shadow-xs">
      {cover && item.kind !== 'text' && (
        <img src={cover} alt="" referrerPolicy="no-referrer" className="h-16 w-24 shrink-0 rounded-md object-cover" onError={(e) => (e.currentTarget.style.display = 'none')} />
      )}
      <div className="min-w-0 flex-1">
        {item.kind === 'text' ? (
          <blockquote className="whitespace-pre-wrap border-l-2 border-hairline-strong pl-2.5 text-[14px] leading-relaxed text-body">{item.content}</blockquote>
        ) : (
          <div className="flex items-center gap-1.5">
            <M.icon className="h-3.5 w-3.5 shrink-0 text-muted-soft" />
            {item.url ? (
              <a href={item.url} target="_blank" rel="noopener noreferrer" className="truncate text-[14px] font-medium text-ink hover:underline">
                {itemTitle(item)}
              </a>
            ) : (
              <span className="truncate text-[14px] font-medium text-ink">{itemTitle(item)}</span>
            )}
          </div>
        )}
        {item.kind === 'link' && item.content && <div className="mt-1 line-clamp-2 text-[12.5px] text-muted">{item.content}</div>}
        {item.note && <div className="mt-1 text-[12.5px] text-tone-info">“{item.note}”</div>}
        <div className="mt-1.5 flex items-center gap-1.5 text-[11.5px] text-muted-soft">
          <span>收藏 · {M.label}</span>
          {site && <span className="truncate">· {site}</span>}
          <span>· {fmtDate(item.created_at)}</span>
        </div>
      </div>
      <div className="flex shrink-0 flex-col gap-1">
        <button type="button" className="ui-icon-btn h-7 w-7" title="在收藏中打开" aria-label="在收藏中打开" onClick={() => openCollectItem(item.id)}>
          {item.kind === 'video' || item.kind === 'audio' ? <Play className="h-3.5 w-3.5" /> : <Pencil className="h-3.5 w-3.5" />}
        </button>
        {item.url && (
          <a href={item.url} target="_blank" rel="noopener noreferrer" className="ui-icon-btn h-7 w-7" title="打开原链接" aria-label="打开原链接">
            <ExternalLink className="h-3.5 w-3.5" />
          </a>
        )}
      </div>
    </div>
  )
}

function CollectNodeView({ node, deleteNode, editor }: NodeViewProps) {
  const id = String(node.attrs.collectId || '')
  return (
    <NodeViewWrapper contentEditable={false} data-collect-block={id}>
      <CollectBlockCard collectId={id} onRemove={editor.isEditable ? deleteNode : undefined} />
    </NodeViewWrapper>
  )
}

/** Block embedding a collect item: stored as `<div data-collect="<id>"></div>` in Markdown. */
export const CollectBlock = Node.create({
  name: 'collectBlock',
  group: 'block',
  atom: true,
  draggable: true,

  addAttributes() {
    return {
      collectId: {
        default: '',
        parseHTML: (el) => el.getAttribute('data-collect') || '',
        renderHTML: (attrs) => ({ 'data-collect': attrs.collectId || '' }),
      },
    }
  },

  parseHTML() {
    return [{ tag: 'div[data-collect]' }]
  },

  renderHTML({ HTMLAttributes }) {
    return ['div', mergeAttributes(HTMLAttributes)]
  },

  markdownTokenName: 'html',
  parseMarkdown(token: any, helpers: any) {
    const raw = (token?.text || token?.raw || '').trim()
    const m = COLLECT_HTML_RE.exec(raw)
    if (!m) return []
    return helpers.createNode('collectBlock', { collectId: m[1] })
  },
  renderMarkdown(node: any) {
    return `<div data-collect="${node?.attrs?.collectId || ''}"></div>\n\n`
  },

  addNodeView() {
    return ReactNodeViewRenderer(CollectNodeView)
  },
})

/** "/收藏" picker: search collect items and insert a collect block. */
export function CollectPickerPanel({ rect, editor, onClose }: { rect: DOMRect; editor: Editor; onClose: () => void }) {
  const [q, setQ] = useState('')
  const [items, setItems] = useState<CollectItem[] | null>(null)
  const [active, setActive] = useState(0)
  const seq = useRef(0)
  useEffect(() => {
    const n = ++seq.current
    const t = setTimeout(
      () =>
        collectApi.list({ q: q.trim(), limit: 12, archived: 'all' }).then(
          (r) => n === seq.current && (setItems(r.items), setActive(0)),
          () => n === seq.current && setItems([]),
        ),
      q ? 200 : 0,
    )
    return () => clearTimeout(t)
  }, [q])
  const pick = (it: CollectItem) => {
    editor.chain().focus().insertContent({ type: 'collectBlock', attrs: { collectId: it.id } }).run()
    onClose()
  }
  return (
    <Floating rect={rect} onClose={onClose} width={380}>
      <div className="relative">
        <Search className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
        <input
          autoFocus
          value={q}
          onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => {
            if (!items?.length) return
            if (e.key === 'ArrowDown') (e.preventDefault(), setActive((i) => (i + 1) % items.length))
            else if (e.key === 'ArrowUp') (e.preventDefault(), setActive((i) => (i - 1 + items.length) % items.length))
            else if (e.key === 'Enter' && !e.nativeEvent.isComposing) (e.preventDefault(), pick(items[active]))
          }}
          placeholder="搜索收藏，支持 tag: kind: 前缀…"
          className="ui-input ui-input-sm w-full pl-7"
        />
      </div>
      <div className="mt-1 max-h-[300px] overflow-y-auto" role="listbox" aria-label="收藏">
        {items === null ? (
          <div className="flex items-center gap-2 px-2 py-3 text-[12px] text-muted">
            <Loader2 className="h-3.5 w-3.5 animate-spin" /> 加载中…
          </div>
        ) : items.length === 0 ? (
          <div className="px-2 py-3 text-[12px] text-muted">{q ? '没有匹配的收藏' : '还没有收藏'}</div>
        ) : (
          items.map((it, i) => {
            const M = KIND_META[it.kind]
            return (
              <button
                key={it.id}
                type="button"
                role="option"
                aria-selected={i === active}
                onMouseEnter={() => setActive(i)}
                onClick={() => pick(it)}
                className={`flex w-full items-start gap-2 rounded-md px-2 py-1.5 text-left ${i === active ? 'bg-surface-strong' : ''}`}
              >
                <M.icon className="mt-0.5 h-3.5 w-3.5 shrink-0 text-muted-soft" />
                <span className="min-w-0 flex-1">
                  <span className="line-clamp-1 text-[13px] text-ink">{it.kind === 'text' ? it.content : itemTitle(it)}</span>
                  <span className="line-clamp-1 text-[11px] text-muted-soft">
                    {it.source_label || it.meta?.site || hostOf(it.url) || M.label} · {fmtDate(it.created_at)}
                  </span>
                </span>
              </button>
            )
          })
        )}
      </div>
    </Floating>
  )
}
