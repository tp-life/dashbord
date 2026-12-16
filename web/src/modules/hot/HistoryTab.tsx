import { useEffect, useRef, useState } from 'react'
import { ChevronLeft, ChevronRight, History, SearchX } from 'lucide-react'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, SearchField, Segmented, Tag, Toolbar } from '../../ui/kit'
import { hotApi, sourceLabel, type HotHistoryEntry } from './api'

type Category = 'all' | 'tech' | 'general'

// sv-SE formats local dates as YYYY-MM-DD.
const day = (d: Date) => d.toLocaleDateString('sv-SE')
const shift = (date: string, n: number) => {
  const d = new Date(date + 'T12:00:00')
  d.setDate(d.getDate() + n)
  return day(d)
}
const clock = (ts: number) => new Date(ts * 1000).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
const dayClock = (ts: number) => new Date(ts * 1000).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })

function duration(e: HotHistoryEntry): string {
  const m = Math.round((e.last_ts - e.first_ts) / 60)
  if (m < 1) return '采样 1 次'
  return m < 60 ? `在榜 ${m} 分钟` : `在榜 ${(m / 60).toFixed(m < 600 ? 1 : 0)} 小时`
}

/** Rankings of past days and search over everything kept, including topics that dropped off. */
export function HistoryTab({ onOpen, seen }: { onOpen: (id: string) => void; seen: Set<string> }) {
  const [date, setDate] = useState(() => day(new Date()))
  const [category, setCategory] = useState<Category>('all')
  const [q, setQ] = useState('')
  const [data, setData] = useState<{ entries: HotHistoryEntry[]; note: string } | null>(null)
  const [oldest, setOldest] = useState('')
  const [error, setError] = useState('')
  const [tick, setTick] = useState(0)
  const seq = useRef(0)
  const query = q.trim()
  const today = day(new Date())

  useEffect(() => {
    const n = ++seq.current
    const run = async () => {
      try {
        let next: { entries: HotHistoryEntry[]; note: string }
        if (query) {
          const r = await hotApi.search(query)
          const entries = r.entries.filter((e) => category === 'all' || e.category === category)
          next = { entries, note: r.more ? '结果较多，只显示最近的 200 条' : `${entries.length} 条结果` }
        } else {
          const r = await hotApi.history(date, category)
          if (n === seq.current) setOldest(r.oldest)
          next = { entries: r.entries, note: r.total > r.entries.length ? `共 ${r.total} 条，显示前 ${r.entries.length} 条` : `共 ${r.total} 条` }
        }
        if (n !== seq.current) return
        setData(next)
        setError('')
      } catch (e: any) {
        if (n === seq.current) setError(e.message)
      }
    }
    const t = setTimeout(run, query ? 250 : 0)
    return () => clearTimeout(t)
  }, [query, date, category, tick])

  return (
    <Page>
      <PageHeader title="历史热点" description="按日期回看热榜，或搜索保留期内的标题，包括已经下榜的热点。保留天数可在设置中调整。" />
      <Toolbar end={<SearchField value={q} onChange={setQ} placeholder="搜索标题，空格分隔多个词" />}>
        <Segmented
          value={category}
          onChange={setCategory}
          options={[
            { value: 'all', label: '全部' },
            { value: 'tech', label: '技术' },
            { value: 'general', label: '综合' },
          ]}
        />
        {!query && (
          <div className="flex items-center gap-1">
            <button type="button" aria-label="前一天" disabled={!!oldest && date <= oldest} onClick={() => setDate(shift(date, -1))} className="ui-icon-btn h-9 w-9">
              <ChevronLeft className="h-4 w-4" />
            </button>
            <input type="date" aria-label="日期" value={date} min={oldest || undefined} max={today} onChange={(e) => e.target.value && setDate(e.target.value)} className="ui-input h-9 w-auto" />
            <button type="button" aria-label="后一天" disabled={date >= today} onClick={() => setDate(shift(date, 1))} className="ui-icon-btn h-9 w-9">
              <ChevronRight className="h-4 w-4" />
            </button>
          </div>
        )}
      </Toolbar>

      {error && (
        <Notice
          tone="error"
          action={
            <button type="button" onClick={() => setTick((t) => t + 1)} className="ui-btn ui-btn-sm">
              重试
            </button>
          }
        >
          加载失败：{error}
        </Notice>
      )}
      {!data ? (
        !error && <div className="ui-skeleton h-72 rounded-xl" />
      ) : data.entries.length === 0 ? (
        <EmptyState icon={query ? SearchX : History} title={query ? '没有匹配的热点' : '这一天没有记录'} description={query ? '换个关键词试试，只能搜到保留期内的标题。' : '面板未运行或采样已过保留期。'} />
      ) : (
        <Card flush>
          <div className="border-b border-hairline-soft px-4 py-2 text-[12px] text-muted">{data.note}</div>
          <div className="divide-y divide-hairline-soft">
            {data.entries.map((e) => (
              <button
                key={e.id}
                type="button"
                onClick={() => onOpen(e.id)}
                className={`ui-row-hover block w-full px-4 py-2.5 text-left ${e.matched_keywords?.length ? 'bg-tone-warn-soft/25' : ''} ${e.seen || seen.has(e.id) ? 'opacity-70' : ''}`}
              >
                <div className="text-[13px] font-medium text-ink">{e.title}</div>
                <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[12px] text-muted">
                  {e.platforms.map((p) => (
                    <Tag key={p}>{sourceLabel(p)}</Tag>
                  ))}
                  {!!e.best_rank && <span className="tabular-nums">最高第 {e.best_rank}</span>}
                  <span className="tabular-nums">{query ? `${dayClock(e.first_ts)} – ${dayClock(e.last_ts)}` : `${clock(e.first_ts)} – ${clock(e.last_ts)} · ${duration(e)}`}</span>
                  {e.matched_keywords?.map((k) => (
                    <Pill key={k} tone="warn">
                      #{k}
                    </Pill>
                  ))}
                </div>
              </button>
            ))}
          </div>
        </Card>
      )}
    </Page>
  )
}
