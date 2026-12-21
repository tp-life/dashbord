import { useEffect, useMemo, useRef, useState, type DragEvent } from 'react'
import { exportToSvg, MIME_TYPES, serializeLibraryAsJSON } from '@excalidraw/excalidraw'
import type { LibraryItem } from '@excalidraw/excalidraw/types'
import { ChevronRight, Loader2, Search } from 'lucide-react'
import { DIAGRAM_LIBRARIES, LIBRARY_CATEGORIES, loadLibrary, type DiagramLibrary, type DiagramLibraryItem, type LibraryCategory } from './libraries'
import { DIAGRAM_TEMPLATES } from './templates'
import type { DiagramIR } from './types'

type Elements = LibraryItem['elements']

/** Library JSON in the format Excalidraw accepts on drop. */
export function libraryPayload(elements: Elements): string {
  return serializeLibraryAsJSON([{ id: 'drop', status: 'published', created: 1, elements }])
}

const THUMBS = new Map<string, string>()

function Thumb({ item, onInsert }: { item: DiagramLibraryItem; onInsert: (els: Elements) => void }) {
  const ref = useRef<HTMLButtonElement | null>(null)
  const [svg, setSvg] = useState(() => THUMBS.get(item.id) || '')

  useEffect(() => {
    const el = ref.current
    if (svg || !el) return
    let alive = true
    const obs = new IntersectionObserver(
      (entries) => {
        if (!entries.some((e) => e.isIntersecting)) return
        obs.disconnect()
        void exportToSvg({
          elements: item.elements,
          appState: { exportBackground: false, viewBackgroundColor: '#ffffff' },
          files: null,
          exportPadding: 4,
          skipInliningFonts: true, // the editor already registered the fonts on this page
        }).then((node: SVGSVGElement) => {
          THUMBS.set(item.id, node.outerHTML)
          if (alive) setSvg(node.outerHTML)
        }, () => undefined)
      },
      { rootMargin: '120px' },
    )
    obs.observe(el)
    return () => {
      alive = false
      obs.disconnect()
    }
  }, [item, svg])

  const onDragStart = (e: DragEvent) => {
    e.dataTransfer.effectAllowed = 'copy'
    e.dataTransfer.setData(MIME_TYPES.excalidrawlib, libraryPayload(item.elements))
  }

  return (
    <button ref={ref} type="button" draggable onDragStart={onDragStart} onClick={() => onInsert(item.elements)} title={`${item.name}（点击插入，或拖到画布）`} className="dgm-lib-item">
      <span className="dgm-lib-thumb" dangerouslySetInnerHTML={{ __html: svg }} />
      <span className="dgm-lib-name">{item.name}</span>
    </button>
  )
}

function LibrarySection({ lib, query, defaultOpen, onInsert }: { lib: DiagramLibrary; query: string; defaultOpen: boolean; onInsert: (els: Elements) => void }) {
  const [open, setOpen] = useState(defaultOpen)
  const [items, setItems] = useState<DiagramLibraryItem[] | null>(null)
  const [err, setErr] = useState('')
  const wanted = open || !!query

  useEffect(() => {
    if (!wanted || items) return
    let alive = true
    setErr('')
    loadLibrary(lib).then(
      (r) => alive && setItems(r),
      (e) => alive && setErr(String(e?.message || e)),
    )
    return () => {
      alive = false
    }
  }, [wanted, items, lib])

  const shown = useMemo(() => {
    if (!items || !query) return items
    if (lib.title.toLowerCase().includes(query)) return items
    return items.filter((i) => `${i.name} ${i.keywords}`.toLowerCase().includes(query))
  }, [items, lib.title, query])

  if (query && shown && !shown.length) return null
  return (
    <section>
      <button type="button" aria-expanded={wanted} onClick={() => setOpen((v) => !v)} className="dgm-lib-head">
        <ChevronRight className={`h-3.5 w-3.5 transition-transform ${wanted ? 'rotate-90' : ''}`} />
        <span>{lib.title}</span>
        {lib.author && <span className="dgm-lib-author">{lib.author}</span>}
      </button>
      {wanted &&
        (err ? (
          <div className="dgm-lib-note">加载失败：{err}</div>
        ) : !shown ? (
          <div className="dgm-lib-note">
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
          </div>
        ) : (
          <div className="dgm-lib-grid">
            {shown.map((it) => (
              <Thumb key={it.id} item={it} onInsert={onInsert} />
            ))}
          </div>
        ))}
    </section>
  )
}

/** Built-in shape libraries and whole-board templates, shown in the editor's sidebar. */
export function LibraryPanel({ onInsert, onTemplate }: { onInsert: (els: Elements) => void; onTemplate: (ir: DiagramIR) => void }) {
  const [tab, setTab] = useState<LibraryCategory | 'template'>('arch')
  const [query, setQuery] = useState('')
  const q = query.trim().toLowerCase()
  // A search looks through every category.
  const libs = DIAGRAM_LIBRARIES.filter((l) => q || l.category === tab)

  return (
    <div className="dgm-lib">
      <label className="dgm-lib-search">
        <Search className="h-3.5 w-3.5" />
        <input value={query} onChange={(e) => setQuery(e.target.value)} onKeyDown={(e) => e.stopPropagation()} placeholder="搜索图形，如 数据库、继承、S3" />
      </label>
      {!q && (
        <div className="dgm-lib-tabs" role="tablist">
          {[...LIBRARY_CATEGORIES, { id: 'template' as const, label: '模板' }].map((c) => (
            <button key={c.id} type="button" role="tab" aria-selected={tab === c.id} onClick={() => setTab(c.id)}>
              {c.label}
            </button>
          ))}
        </div>
      )}
      <div className="dgm-lib-body">
        {!q && tab === 'template'
          ? DIAGRAM_TEMPLATES.map((t) => (
              <button key={t.id} type="button" onClick={() => onTemplate(t.ir)} className="dgm-lib-template">
                <strong>{t.title}</strong>
                <span>{t.hint}</span>
              </button>
            ))
          : libs.map((l, i) => <LibrarySection key={l.id} lib={l} query={q} defaultOpen={i === 0} onInsert={onInsert} />)}
      </div>
    </div>
  )
}
