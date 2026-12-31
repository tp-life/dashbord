import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import { Flame } from 'lucide-react'
import { authLostEvent } from '@workbench/shell'
import { Tag, useLiveEvent, Widget } from './runtime'
import { hotApi, sourceLabel, type HotCluster } from './api'

const ClusterDetailDrawer = lazy(() => import('./DetailDrawer').then((m) => ({ default: m.ClusterDetailDrawer })))

type HotWidgetEntry = { c: HotCluster; filler: boolean }
const hotWidgetCache = new Map<'all' | 'tech', { items: HotWidgetEntry[]; at: number }>()
let authListenerBound = false
function ensureHotCacheAuthReset() {
  if (authListenerBound || typeof window === 'undefined') return
  authListenerBound = true
  window.addEventListener(authLostEvent(), () => hotWidgetCache.clear())
}

const HOT_DEDUP_MS = 15_000

export function HotRisingWidget({ active }: { active: boolean }) {
  ensureHotCacheAuthReset()
  const [cat, setCat] = useState<'all' | 'tech'>('all')
  const [items, setItems] = useState<HotWidgetEntry[] | null>(() => hotWidgetCache.get('all')?.items ?? null)
  const [error, setError] = useState('')
  const [selected, setSelected] = useState<HotCluster | null>(null)
  const [seen, setSeen] = useState<Set<string>>(() => new Set())
  const seq = useRef(0)
  const abortRef = useRef<AbortController | null>(null)

  const load = useCallback((force = false) => {
    const cached = hotWidgetCache.get(cat)
    if (cached) {
      setItems(cached.items)
      if (!force && Date.now() - cached.at < HOT_DEDUP_MS) return
    }
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    const n = ++seq.current
    hotApi.aggregate({ category: cat }, ctl.signal).then(
      (r) => {
        if (ctl.signal.aborted || n !== seq.current) return
        const list = r.clusters || []
        const rising = list.filter((c) => c.rising || c.is_new).slice(0, 8)
        // Top topics fill up a quiet hour, marked as such.
        const rest = list.filter((c) => !c.rising && !c.is_new).slice(0, 8 - rising.length)
        const next = [...rising.map((c) => ({ c, filler: false })), ...rest.map((c) => ({ c, filler: true }))]
        hotWidgetCache.set(cat, { items: next, at: Date.now() })
        setItems(next)
        setError('')
      },
      (e) => {
        if (!ctl.signal.aborted && n === seq.current) setError(e.message)
      },
    )
  }, [cat])

  useEffect(() => {
    if (!active) {
      abortRef.current?.abort()
      return
    }
    const cached = hotWidgetCache.get(cat)
    setItems(cached?.items ?? null)
    load(false)
    return () => abortRef.current?.abort()
  }, [active, cat, load])
  useLiveEvent((m) => {
    if (m.type === 'hot.changed' || m.type === 'reset') {
      hotWidgetCache.clear()
      if (active) load(true)
    }
  })

  return (
    <>
      <Widget
        title="热点 · 正在上升"
        icon={Flame}
        iconTone="text-tone-error bg-tone-error-soft border-tone-error-line"
        href="#hot/aggregate"
        linkLabel="全部热点"
        actions={
          <div role="tablist" className="inline-flex h-6 items-center rounded-md border border-hairline bg-surface-sunken p-0.5 text-[11px]">
            {(
              [
                ['all', '全部'],
                ['tech', '技术'],
              ] as const
            ).map(([k, lbl]) => (
              <button
                key={k}
                type="button"
                role="tab"
                aria-selected={cat === k}
                onClick={() => setCat(k)}
                className={`h-full rounded-[4px] px-2 ${cat === k ? 'bg-canvas font-medium text-ink shadow-xs' : 'text-muted hover:text-ink'}`}
              >
                {lbl}
              </button>
            ))}
          </div>
        }
      >
        <div className="flex-1 p-4">
          {items === null ? (
            error ? (
              <div className="py-6 text-center text-[12px] text-tone-error">加载失败：{error}</div>
            ) : (
              <div className="space-y-2">
                <div className="ui-skeleton h-7" />
                <div className="ui-skeleton h-7" />
                <div className="ui-skeleton h-7" />
              </div>
            )
          ) : items.length === 0 ? (
            <div className="py-6 text-center text-[12px] text-muted">暂无热点采样数据，进入热点模块可手动刷新</div>
          ) : (
            <div className="divide-y divide-hairline-soft">
              {items.map(({ c, filler }) => (
                <button
                  key={c.id}
                  type="button"
                  onClick={() => setSelected(c)}
                  className={`ui-row-hover flex w-full items-center gap-2.5 rounded-md px-1.5 py-2 text-left text-[13px] ${c.seen || seen.has(c.id) ? 'opacity-70' : ''}`}
                >
                  <span className={`w-8 shrink-0 text-center font-mono text-[11px] tabular-nums ${c.rising ? 'font-semibold text-tone-error' : filler ? 'text-muted-soft' : 'text-tone-ok'}`}>
                    {c.rising ? `↑${c.rank_delta}` : filler ? '热门' : '新'}
                  </span>
                  <span className="min-w-0 flex-1 truncate text-ink">{c.title}</span>
                  <Tag>{sourceLabel(c.platforms[0] || '')}</Tag>
                </button>
              ))}
            </div>
          )}
        </div>
      </Widget>
      {selected && (
        <Suspense fallback={null}>
          <ClusterDetailDrawer key={selected.id} id={selected.id} initial={selected} onClose={() => setSelected(null)} onSeen={(id) => setSeen((s) => new Set(s).add(id))} />
        </Suspense>
      )}
    </>
  )
}
