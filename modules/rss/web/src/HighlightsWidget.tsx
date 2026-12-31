import { useCallback, useEffect, useRef, useState } from 'react'
import { Highlighter } from 'lucide-react'
import { authLostEvent } from '@workbench/shell'
import { useLiveEvent } from './runtime'
import { Widget } from './runtime'
import { annColor } from './books/api'
import { openHighlight } from './HighlightsView'
import { readingApi, type Highlight } from './reading'

let highlightsCache: { day: string; list: Highlight[]; at: number } | null = null
let highlightsAuthBound = false
function ensureHighlightsAuthReset() {
  if (highlightsAuthBound || typeof window === 'undefined') return
  highlightsAuthBound = true
  window.addEventListener(authLostEvent(), () => {
    highlightsCache = null
  })
}

/** 首页 · 划线回顾: five highlights a day, the same on every synced device. */
export function HighlightsReviewWidget({ active }: { active: boolean }) {
  ensureHighlightsAuthReset()
  const todayKey = new Date().toLocaleDateString('sv')
  const [list, setList] = useState<Highlight[] | null>(() => (highlightsCache?.day === todayKey ? highlightsCache.list : null))
  const abortRef = useRef<AbortController | null>(null)
  const load = useCallback((force = false) => {
    // "sv" formats as YYYY-MM-DD in local time.
    const day = new Date().toLocaleDateString('sv')
    if (!force && highlightsCache && highlightsCache.day === day && Date.now() - highlightsCache.at < 15_000) return
    abortRef.current?.abort()
    const ctl = new AbortController()
    abortRef.current = ctl
    readingApi.review(day, ctl.signal).then(
      (next) => {
        if (ctl.signal.aborted) return
        highlightsCache = { day, list: next, at: Date.now() }
        setList(next)
      },
      () => {
        if (!ctl.signal.aborted) setList((p) => p ?? [])
      },
    )
  }, [])
  useEffect(() => {
    if (!active) {
      abortRef.current?.abort()
      return
    }
    load(false)
    return () => abortRef.current?.abort()
  }, [active, load])
  useLiveEvent((m) => {
    if (m.type === 'rss.changed' || m.type === 'books.changed' || m.type === 'reset') {
      highlightsCache = null
      if (active) load(true)
    }
  })
  return (
    <Widget title="划线回顾" icon={Highlighter} iconTone="text-tone-warn bg-tone-warn-soft border-tone-warn-line" href="#rss/highlights" linkLabel="全部划线">
      {!list ? (
        <div className="ui-skeleton m-3 h-24 rounded-lg" />
      ) : !list.length ? (
        <div className="px-4 py-6 text-center text-[12.5px] text-muted">还没有划线。读文章或书的时候选中一段文字，点「划线」，每天会在这里抽几条重温。</div>
      ) : (
        <ul className="divide-y divide-hairline-soft">
          {list.map((h) => (
            <li key={h.id}>
              <button type="button" onClick={() => openHighlight(h)} className="block w-full min-w-0 px-4 py-2.5 text-left hover:bg-surface" title="回到原处">
                <span className="line-clamp-3 border-l-2 pl-2.5 text-[13px] leading-relaxed text-ink" style={{ borderColor: annColor(h.color).solid }}>
                  {h.exact}
                </span>
                {h.note && <span className="mt-1 line-clamp-2 pl-3 text-[12px] text-muted">{h.note}</span>}
                <span className="mt-1 block truncate pl-3 text-[11.5px] text-muted-soft">{h.kind === 'book' ? `《${h.title}》` : h.title}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </Widget>
  )
}
