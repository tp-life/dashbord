import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { BookOpen, Copy, ExternalLink, Highlighter, Layers, Newspaper, NotebookPen, Search, StickyNote } from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { useLiveEvent } from '../../shell/live'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { copyText, COPY_FAILED } from '../../ui/clipboard'
import { EmptyState } from '../../ui/kit'
import { formatTime } from '../../api'
import { ANN_COLORS, annColor, openBookAt, type AnnColor } from './books/api'
import { QuoteToNoteDialog } from './NoteTarget'
import { openArticleMark, readingApi, type Highlight } from './reading'

/** Opens a highlight where it was made; its web page when the article is not on this device. */
export function openHighlight(h: Highlight) {
  if (h.kind === 'book') openBookAt(h.source_id, h.locator || '')
  else if (h.source_id) openArticleMark(h.source_id, h.id)
  else if (h.url) window.open(h.url, '_blank', 'noopener,noreferrer')
}

const sourceKey = (h: Highlight) => h.kind + '|' + (h.source_id || h.url || h.title) + '|' + h.title

function groupBySource(list: Highlight[]) {
  const groups = new Map<string, Highlight[]>()
  for (const h of list) {
    const k = sourceKey(h)
    if (!groups.has(k)) groups.set(k, [])
    groups.get(k)!.push(h)
  }
  return [...groups.values()]
}

function toMarkdown(list: Highlight[]): string {
  const esc = (s: string) => s.replace(/([[\]])/g, '\\$1')
  return groupBySource(list)
    .map((g) => {
      const h = g[0]
      const head = h.kind === 'book' ? `《${h.title}》` : h.url ? `[${esc(h.title)}](${h.url})${h.sub ? ' · ' + h.sub : ''}` : h.title
      return `## ${head}\n\n` + g.map((x) => '> ' + x.exact.trim().replace(/\n+/g, '\n> ') + (x.note ? `\n\n${x.note}` : '')).join('\n\n')
    })
    .join('\n\n')
}

/** #rss/highlights: every highlight in articles and books, filtered, with links back. */
export function HighlightsView() {
  const { notify } = useShell()
  const { enabled } = useFeatures()
  const [kind, setKind] = useState<'' | 'article' | 'book'>('')
  const [color, setColor] = useState<AnnColor | ''>('')
  const [q, setQ] = useState('')
  const [list, setList] = useState<Highlight[] | null>(null)
  const [error, setError] = useState('')
  const [quote, setQuote] = useState('')
  const [cards, setCards] = useState<{ title: string; text: string } | null>(null)
  const seq = useRef(0)

  const load = useCallback(() => {
    const n = ++seq.current
    readingApi.highlights({ kind, color, q: q.trim() }).then(
      (l) => n === seq.current && (setList(l), setError('')),
      (e) => n === seq.current && (setList((p) => p ?? []), setError(e.message)),
    )
  }, [kind, color, q])
  useEffect(() => {
    const t = window.setTimeout(load, q ? 250 : 0)
    return () => window.clearTimeout(t)
  }, [load, q])
  useLiveEvent((m) => {
    if (m.type === 'rss.changed' || m.type === 'books.changed' || m.type === 'reset') load()
  })

  const groups = useMemo(() => groupBySource(list || []), [list])
  const filtered = !!(kind || color || q.trim())
  const text = (l: Highlight[]) => l.map((h) => [h.exact, h.note && `（我的想法：${h.note}）`].filter(Boolean).join('\n')).join('\n\n')
  const iconBtn = 'inline-flex h-6 items-center gap-1 rounded px-1.5 text-[11.5px] text-muted hover:bg-surface-strong hover:text-ink'

  return (
    <div className="flex h-full flex-col bg-canvas">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-hairline px-4 py-2.5 sm:px-6">
        <h1 className="text-[15px] font-semibold text-ink">划线</h1>
        {list && <span className="text-[12px] text-muted">{list.length} 条</span>}
        <div className="inline-flex h-7 items-center rounded-md border border-hairline bg-surface-sunken p-0.5 text-[12px]" role="tablist" aria-label="来源">
          {(
            [
              ['', '全部'],
              ['article', '文章'],
              ['book', '书籍'],
            ] as const
          ).map(([k, label]) => (
            <button key={k} type="button" role="tab" aria-selected={kind === k} onClick={() => setKind(k)} className={`h-full rounded-[5px] px-2.5 ${kind === k ? 'bg-canvas font-medium text-ink shadow-sm' : 'text-muted hover:text-ink'}`}>
              {label}
            </button>
          ))}
        </div>
        <div className="flex items-center gap-1">
          {ANN_COLORS.map((c) => (
            <button
              key={c.id}
              type="button"
              aria-label={`只看${c.label}色`}
              aria-pressed={color === c.id}
              title={color === c.id ? '取消颜色筛选' : `只看${c.label}色`}
              onClick={() => setColor(color === c.id ? '' : c.id)}
              className={`h-4.5 w-4.5 rounded-full border-2 ${color === c.id ? 'border-ink' : 'border-transparent'}`}
              style={{ background: c.solid, width: 18, height: 18 }}
            />
          ))}
        </div>
        <div className="relative min-w-[160px] flex-1 sm:max-w-[280px]">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
          <input className="ui-input h-7 pl-8 text-[12px]" value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索原文、批注、标题" aria-label="搜索划线" />
        </div>
        {!!list?.length && enabled('notes') && (
          <button type="button" className="ui-btn ml-auto" onClick={() => setQuote(toMarkdown(list))} title="把当前列出的划线导出到一篇笔记">
            <NotebookPen className="h-3.5 w-3.5" /> 导出到笔记
          </button>
        )}
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto max-w-[860px] space-y-6 px-4 py-5 sm:px-6">
          {error && <p className="rounded-md bg-tone-error-soft px-3 py-2 text-[12px] text-tone-error">加载失败：{error}</p>}
          {list === null ? (
            <div className="space-y-3" aria-busy="true">
              <div className="ui-skeleton h-5 w-1/2" />
              <div className="ui-skeleton h-16 w-full" />
              <div className="ui-skeleton h-16 w-full" />
            </div>
          ) : groups.length === 0 ? (
            <EmptyState icon={Highlighter} title={filtered ? '没有符合条件的划线' : '还没有划线'} description={filtered ? '换个关键词，或取消筛选。' : '读文章或书的时候选中一段文字，点「划线」，就会收在这里。'} />
          ) : (
            groups.map((g) => {
              const h = g[0]
              const Icon = h.kind === 'book' ? BookOpen : Newspaper
              return (
                <section key={sourceKey(h)}>
                  <div className="mb-2 flex items-center gap-2">
                    <Icon className="h-3.5 w-3.5 shrink-0 text-muted" />
                    <h2 className="min-w-0 truncate text-[13px] font-medium text-ink">{h.title}</h2>
                    {h.kind === 'article' && h.sub && <span className="shrink-0 text-[12px] text-muted-soft">{h.sub}</span>}
                    {enabled('practice') && (
                      <button type="button" className={`${iconBtn} ml-auto shrink-0`} onClick={() => setCards({ title: h.title, text: text(g) })}>
                        <Layers className="h-3 w-3" /> 制卡
                      </button>
                    )}
                  </div>
                  <ul className="divide-y divide-hairline-soft rounded-lg border border-hairline">
                    {g.map((x) => (
                      <li key={x.id} className="group px-3.5 py-3">
                        <button type="button" onClick={() => openHighlight(x)} className="block w-full text-left" title={x.kind === 'article' && !x.source_id ? '文章不在这台设备上，打开原网页' : '回到原处'}>
                          <span className="line-clamp-[8] whitespace-pre-wrap border-l-[3px] pl-3 text-[13.5px] leading-relaxed text-body" style={{ borderColor: annColor(x.color).solid }}>
                            {x.exact}
                          </span>
                          {x.note && (
                            <span className="mt-1.5 flex items-start gap-1.5 pl-3 text-[12.5px] leading-relaxed text-muted">
                              <StickyNote className="mt-0.5 h-3.5 w-3.5 shrink-0" /> <span className="whitespace-pre-wrap">{x.note}</span>
                            </span>
                          )}
                        </button>
                        <div className="mt-1.5 flex items-center gap-1 pl-3 text-[11.5px] text-muted-soft">
                          <span className="truncate">
                            {formatTime(x.created_at)}
                            {x.kind === 'book' && x.sub ? ` · ${x.sub}` : ''}
                          </span>
                          {x.kind === 'article' && !x.source_id && x.url && <ExternalLink className="h-3 w-3 shrink-0" aria-label="文章不在这台设备上" />}
                          <button type="button" className={`${iconBtn} ml-auto`} aria-label="复制" title="复制" onClick={() => copyText(x.exact).then((ok) => notify(ok ? '已复制' : COPY_FAILED, !ok))}>
                            <Copy className="h-3 w-3" />
                          </button>
                        </div>
                      </li>
                    ))}
                  </ul>
                </section>
              )
            })
          )}
        </div>
      </div>
      {quote && <QuoteToNoteDialog markdown={quote} newTitle="划线摘录" title="导出到笔记" description="当前列出的划线会按来源分组，加到所选笔记的末尾。" onClose={() => setQuote('')} />}
      {cards && <GenerateCardsModal open onClose={() => setCards(null)} title={cards.title} text={cards.text} sourceKind="manual" />}
    </div>
  )
}
