import { useCallback, useEffect, useState } from 'react'
import { Highlighter } from 'lucide-react'
import { useLiveEvent } from '../../shell/live'
import { Widget } from '../../workbench/HomeWidgets'
import { annColor } from './books/api'
import { openHighlight } from './HighlightsView'
import { readingApi, type Highlight } from './reading'

/** 首页 · 划线回顾: five highlights a day, the same on every synced device. */
export function HighlightsReviewWidget({ active }: { active: boolean }) {
  const [list, setList] = useState<Highlight[] | null>(null)
  const load = useCallback(() => {
    // "sv" formats as YYYY-MM-DD in local time.
    readingApi.review(new Date().toLocaleDateString('sv')).then(setList, () => setList([]))
  }, [])
  useEffect(() => {
    if (active) load()
  }, [active, load])
  useLiveEvent((m) => {
    if (active && (m.type === 'rss.changed' || m.type === 'books.changed' || m.type === 'reset')) load()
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
