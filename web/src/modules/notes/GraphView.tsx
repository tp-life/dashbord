import { useEffect, useMemo, useRef, useState, type PointerEvent } from 'react'
import { useShell } from '../../shell/context'
import { Dialog } from '../../ui/forms'
import { notesApi, noteTitle, openNote, type Note, type NoteLink } from './api'
import { hasTag, TagFilter, useTagCounts } from './tags'

/*
 * Relations between notes: links, and optionally the page tree. Around one note (two steps) or all
 * notes. The layout is a small force simulation writing straight to the SVG, so a frame costs no
 * React render.
 */

const MAX_NODES = 500

interface Sim {
  id: string
  x: number
  y: number
  vx: number
  vy: number
  fixed: boolean
}

interface Edge {
  a: number
  b: number
  tree: boolean
}

interface Graph {
  notes: Note[]
  edges: Edge[]
  degree: number[]
  hidden: number
}

function buildGraph(all: Note[], links: NoteLink[], center: string, tree: boolean, tag: string): Graph {
  const byId = new Map(all.map((n) => [n.id, n]))
  const pairs: { a: string; b: string; tree: boolean }[] = []
  const seen = new Set<string>()
  const add = (a: string, b: string, isTree: boolean) => {
    const k = a < b ? a + b : b + a
    if (a === b || seen.has(k) || !byId.has(a) || !byId.has(b)) return
    seen.add(k)
    pairs.push({ a, b, tree: isTree })
  }
  for (const l of links) add(l.source, l.target, false)
  if (tree) for (const n of all) if (n.parent_id) add(n.parent_id, n.id, true)

  const near = new Map<string, string[]>()
  for (const p of pairs) {
    near.set(p.a, [...(near.get(p.a) || []), p.b])
    near.set(p.b, [...(near.get(p.b) || []), p.a])
  }
  const weight = (id: string) => near.get(id)?.length || 0
  let ids: string[]
  if (center) {
    // Breadth first, so the limit drops the farthest pages.
    ids = [center]
    const found = new Set(ids)
    let ring = [center]
    for (let step = 0; step < 2; step++) {
      const next: string[] = []
      for (const id of ring) for (const o of near.get(id) || []) if (!found.has(o)) (found.add(o), next.push(o))
      next.sort((x, y) => weight(y) - weight(x))
      ids.push(...next)
      ring = next
    }
  } else {
    ids = all.filter((n) => !tag || hasTag(n, tag)).map((n) => n.id)
    ids.sort((x, y) => weight(y) - weight(x))
  }
  const shown = ids.slice(0, MAX_NODES)
  const index = new Map(shown.map((id, i) => [id, i]))
  const edges = pairs.filter((p) => index.has(p.a) && index.has(p.b)).map((p) => ({ a: index.get(p.a)!, b: index.get(p.b)!, tree: p.tree }))
  const degree = shown.map(() => 0)
  for (const e of edges) (degree[e.a]++, degree[e.b]++)
  return { notes: shown.map((id) => byId.get(id)!), edges, degree, hidden: ids.length - shown.length }
}

/** One step of the simulation; `heat` falls from 1 to 0. */
function tick(nodes: Sim[], edges: Edge[], heat: number) {
  for (let i = 0; i < nodes.length; i++) {
    const a = nodes[i]
    for (let j = i + 1; j < nodes.length; j++) {
      const b = nodes[j]
      let dx = a.x - b.x
      let dy = a.y - b.y
      let d2 = dx * dx + dy * dy
      if (d2 > 250_000) continue
      if (d2 < 1) (dx = (i % 7) - 3 || 1, dy = (j % 5) - 2 || 1, (d2 = dx * dx + dy * dy))
      const f = (2600 * heat) / d2
      a.vx += dx * f
      a.vy += dy * f
      b.vx -= dx * f
      b.vy -= dy * f
    }
    // Gravity keeps unconnected pages in view.
    a.vx -= a.x * 0.02 * heat
    a.vy -= a.y * 0.02 * heat
  }
  for (const e of edges) {
    const a = nodes[e.a]
    const b = nodes[e.b]
    const dx = b.x - a.x
    const dy = b.y - a.y
    const d = Math.sqrt(dx * dx + dy * dy) || 1
    const f = ((d - 85) / d) * 0.09 * heat
    a.vx += dx * f
    a.vy += dy * f
    b.vx -= dx * f
    b.vy -= dy * f
  }
  for (const n of nodes) {
    if (n.fixed) {
      n.vx = n.vy = 0
      continue
    }
    const v = Math.hypot(n.vx, n.vy)
    const k = v > 30 ? 30 / v : 1
    n.x += n.vx * k
    n.y += n.vy * k
    n.vx *= 0.6
    n.vy *= 0.6
  }
}

function GraphCanvas({ graph, center, onOpen }: { graph: Graph; center: string; onOpen: (id: string) => void }) {
  const svg = useRef<SVGSVGElement | null>(null)
  const view = useRef<SVGGElement | null>(null)
  const sim = useRef<Sim[]>([])
  const cam = useRef({ x: 0, y: 0, k: 1, auto: true })
  const wake = useRef<() => void>(() => {})
  const drag = useRef<{ node: number; x: number; y: number; moved: boolean } | null>(null)
  const pointers = useRef(new Map<number, { x: number; y: number }>())
  const [hover, setHover] = useState(-1)

  const near = useMemo(() => {
    const m = graph.notes.map((_, i) => new Set([i]))
    for (const e of graph.edges) (m[e.a].add(e.b), m[e.b].add(e.a))
    return m
  }, [graph])
  // Every label on a large graph is unreadable: name the best connected pages.
  const labelled = useMemo(() => {
    if (graph.notes.length <= 60) return null
    return new Set(graph.degree.map((d, i) => [d, i]).sort((a, b) => b[0] - a[0]).slice(0, graph.notes.length > 150 ? 12 : 25).map((x) => x[1]))
  }, [graph])

  const paint = () => {
    const g = view.current
    const el = svg.current
    if (!g || !el) return
    const nodes = sim.current
    const { width, height } = el.getBoundingClientRect()
    const c = cam.current
    if (c.auto && nodes.length) {
      let [x0, y0, x1, y1] = [Infinity, Infinity, -Infinity, -Infinity]
      for (const n of nodes) ((x0 = Math.min(x0, n.x)), (x1 = Math.max(x1, n.x)), (y0 = Math.min(y0, n.y)), (y1 = Math.max(y1, n.y)))
      c.k = Math.min(1.4, (width - 120) / Math.max(1, x1 - x0), (height - 80) / Math.max(1, y1 - y0))
      c.x = -((x0 + x1) / 2) * c.k
      c.y = -((y0 + y1) / 2) * c.k
    }
    g.setAttribute('transform', `translate(${width / 2 + c.x} ${height / 2 + c.y}) scale(${c.k})`)
    // Zoomed out, pages and titles keep a readable size on screen.
    const size = Math.max(1, 0.85 / c.k)
    const lines = g.querySelectorAll<SVGLineElement>('line')
    graph.edges.forEach((e, i) => {
      const [a, b, l] = [nodes[e.a], nodes[e.b], lines[i]]
      if (!l || !a || !b) return
      l.setAttribute('x1', String(a.x))
      l.setAttribute('y1', String(a.y))
      l.setAttribute('x2', String(b.x))
      l.setAttribute('y2', String(b.y))
    })
    g.querySelectorAll<SVGAElement>('a').forEach((a) => {
      const i = Number(a.dataset.i)
      if (nodes[i]) a.setAttribute('transform', `translate(${nodes[i].x} ${nodes[i].y}) scale(${size})`)
    })
  }

  useEffect(() => {
    const old = new Map(sim.current.map((n) => [n.id, n]))
    sim.current = graph.notes.map((n, i) => {
      const o = old.get(n.id)
      // A spiral by rank: well connected pages start in the middle.
      const t = i * 2.4
      const d = 26 * Math.sqrt(i)
      return { id: n.id, x: o?.x ?? d * Math.cos(t), y: o?.y ?? d * Math.sin(t), vx: 0, vy: 0, fixed: false }
    })
    cam.current = { x: 0, y: 0, k: 1, auto: true }
    let heat = 1
    let raf = 0
    const step = () => {
      raf = 0
      const until = performance.now() + 10
      do {
        tick(sim.current, graph.edges, heat)
        heat *= 0.985
      } while (heat > 0.02 && performance.now() < until)
      paint()
      if (heat > 0.02) raf = requestAnimationFrame(step)
    }
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
      const end = performance.now() + 1500
      while (heat > 0.02 && performance.now() < end) (tick(sim.current, graph.edges, heat), (heat *= 0.97))
      heat = 0
      paint()
    } else step()
    wake.current = () => {
      heat = Math.max(heat, 0.3)
      if (!raf) raf = requestAnimationFrame(step)
    }
    const ro = new ResizeObserver(paint)
    if (svg.current) ro.observe(svg.current)
    return () => {
      cancelAnimationFrame(raf)
      ro.disconnect()
      wake.current = () => {}
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [graph])

  const zoomAt = (px: number, py: number, f: number) => {
    const el = svg.current
    if (!el) return
    const r = el.getBoundingClientRect()
    const c = cam.current
    const k = Math.max(0.1, Math.min(4, c.k * f))
    const [x, y] = [px - r.left - r.width / 2, py - r.top - r.height / 2]
    cam.current = { x: x - ((x - c.x) * k) / c.k, y: y - ((y - c.y) * k) / c.k, k, auto: false }
    paint()
  }
  // React attaches wheel listeners as passive: the dialog behind would scroll.
  useEffect(() => {
    const el = svg.current
    if (!el) return
    const onWheel = (e: WheelEvent) => {
      e.preventDefault()
      zoomAt(e.clientX, e.clientY, Math.exp(-e.deltaY * 0.0015))
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const down = (e: PointerEvent, node: number) => {
    if (e.button !== 0) return
    e.stopPropagation()
    pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY })
    drag.current = { node, x: e.clientX, y: e.clientY, moved: false }
    if (node < 0) svg.current?.setPointerCapture(e.pointerId)
  }
  const move = (e: PointerEvent) => {
    const at = pointers.current.get(e.pointerId)
    const d = drag.current
    if (!at || !d) return
    const [dx, dy] = [e.clientX - at.x, e.clientY - at.y]
    if (pointers.current.size === 2) {
      const other = [...pointers.current].find(([id]) => id !== e.pointerId)![1]
      const before = Math.hypot(at.x - other.x, at.y - other.y)
      const after = Math.hypot(e.clientX - other.x, e.clientY - other.y)
      pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY })
      d.moved = true
      if (before > 0) zoomAt((e.clientX + other.x) / 2, (e.clientY + other.y) / 2, after / before)
      return
    }
    if (!d.moved && Math.hypot(e.clientX - d.x, e.clientY - d.y) < 4) return
    if (!d.moved) svg.current?.setPointerCapture(e.pointerId)
    d.moved = true
    pointers.current.set(e.pointerId, { x: e.clientX, y: e.clientY })
    cam.current.auto = false
    if (d.node < 0) {
      cam.current.x += dx
      cam.current.y += dy
      paint()
    } else {
      const n = sim.current[d.node]
      n.fixed = true
      n.x += dx / cam.current.k
      n.y += dy / cam.current.k
      wake.current()
      paint()
    }
  }
  const up = (e: PointerEvent) => {
    pointers.current.delete(e.pointerId)
    const d = drag.current
    if (d && d.node >= 0 && sim.current[d.node]) sim.current[d.node].fixed = false
    // The click that follows still needs to know whether this was a drag.
    if (!pointers.current.size) setTimeout(() => (drag.current = null), 0)
  }

  const lit = hover >= 0 ? near[hover] : null
  return (
    <svg
      ref={svg}
      className="h-full w-full touch-none select-none"
      role="group"
      aria-label="笔记关系图"
      onPointerDown={(e) => down(e, -1)}
      onPointerMove={move}
      onPointerUp={up}
      onPointerCancel={up}
    >
      <g ref={view}>
        {graph.edges.map((e, i) => (
          <line
            key={i}
            stroke={lit && (e.a === hover || e.b === hover) ? 'var(--color-primary)' : 'var(--color-muted-soft)'}
            strokeOpacity={lit && e.a !== hover && e.b !== hover ? 0.1 : graph.edges.length > 300 ? 0.3 : 0.55}
            strokeWidth={1.2}
            strokeDasharray={e.tree ? '3 4' : undefined}
            vectorEffect="non-scaling-stroke"
          />
        ))}
        {/* Best connected pages last, so their titles end up on top. */}
        {graph.notes.map((_, k) => {
          const i = graph.notes.length - 1 - k
          const n = graph.notes[i]
          const on = n.id === center
          const r = (5 + Math.min(9, Math.sqrt(graph.degree[i]) * 2.2)) * (graph.notes.length > 150 ? 0.6 : 1)
          return (
            <a
              key={n.id}
              data-i={i}
              href={`#notes/${n.id}`}
              aria-label={noteTitle(n)}
              draggable={false}
              style={{ opacity: lit && !lit.has(i) ? 0.2 : 1 }}
              className="cursor-pointer outline-none [&:focus-visible_circle]:stroke-ink"
              onPointerDown={(e) => down(e, i)}
              onPointerEnter={() => !drag.current && setHover(i)}
              onPointerLeave={() => !drag.current && setHover(-1)}
              onFocus={() => setHover(i)}
              onBlur={() => setHover(-1)}
              onClick={(e) => {
                if (e.ctrlKey || e.metaKey) return
                e.preventDefault()
                if (!drag.current?.moved) onOpen(n.id)
              }}
            >
              <title>{noteTitle(n)}</title>
              <circle r={r} fill={on ? 'var(--color-primary)' : 'var(--color-muted)'} stroke="var(--color-canvas)" strokeWidth={1.5} />
              {(on || !labelled || labelled.has(i) || lit?.has(i)) && (
                <text y={r + 12} textAnchor="middle" fontSize={11} fill="var(--color-body)" stroke="var(--color-canvas)" strokeWidth={3} paintOrder="stroke" className="pointer-events-none">
                  {noteTitle(n).length > 14 ? noteTitle(n).slice(0, 13) + '…' : noteTitle(n)}
                </text>
              )}
            </a>
          )
        })}
      </g>
    </svg>
  )
}

/** `center` is the page to look around, "" for all pages. */
export function GraphDialog({ notes, center: initial, onClose }: { notes: Note[]; center: string; onClose: () => void }) {
  const { notify } = useShell()
  const [links, setLinks] = useState<NoteLink[] | null>(null)
  const [center, setCenter] = useState(initial)
  const [tree, setTree] = useState(true)
  const [tag, setTag] = useState('')
  const tags = useTagCounts(notes)
  useEffect(() => {
    notesApi.graph().then(setLinks, (e) => {
      notify('读取关系失败：' + e.message, true)
      setLinks([])
    })
  }, [notify])
  // Other pages being saved meanwhile must not restart the layout.
  const [all] = useState(notes)
  const graph = useMemo(() => buildGraph(all, links || [], center, tree, tag), [all, links, center, tree, tag])
  const page = all.find((n) => n.id === initial)
  return (
    <Dialog title="关系图谱" onClose={onClose} wide="xl" mobileFullscreen>
      <div className="mb-2 flex flex-wrap items-center gap-x-4 gap-y-2 text-[12px] text-muted">
        {page && (
          <select aria-label="范围" className="ui-select h-8 w-auto max-w-[220px] text-[12px]" value={center} onChange={(e) => setCenter(e.target.value)}>
            <option value={page.id}>「{noteTitle(page)}」周围两层</option>
            <option value="">全部笔记</option>
          </select>
        )}
        <label className="inline-flex items-center gap-1.5">
          <input type="checkbox" checked={tree} onChange={(e) => setTree(e.target.checked)} /> 显示父子关系（虚线）
        </label>
        <span>
          {graph.notes.length} 个页面 · {graph.edges.filter((e) => !e.tree).length} 条链接
          {graph.hidden > 0 && ` · 还有 ${graph.hidden} 个关系较少的页面未显示`}
        </span>
      </div>
      {!center && (
        <div className="mb-2">
          <TagFilter counts={tags} value={tag} onChange={setTag} />
        </div>
      )}
      <div className="h-[min(62dvh,640px)] overflow-hidden rounded-lg border border-hairline bg-surface">
        {links === null ? (
          <div className="ui-skeleton h-full" />
        ) : (
          <GraphCanvas
            graph={graph}
            center={initial}
            onOpen={(id) => {
              onClose()
              openNote(id)
            }}
          />
        )}
      </div>
      <p className="mt-2 text-[12px] text-muted">点击打开页面，拖动可移动，滚轮或双指缩放。加密笔记里的链接不会显示。</p>
    </Dialog>
  )
}
