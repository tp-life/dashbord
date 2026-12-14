import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, ChevronLeft, GraduationCap, Loader2, Mic, Search } from 'lucide-react'
import { EmptyState, Notice } from '../../ui/kit'
import { videoApi, type PodcastEpisode, type PodcastSource } from './api'

// 转写学习 › 播客单集 (docs/plans/clipper.md §3.8): pick one of the latest episodes of a
// subscribed podcast or of the built-in catalogue; only the picked episode becomes a study entry.

function fmtLen(sec?: number) {
  if (!sec) return ''
  const h = Math.floor(sec / 3600)
  const m = Math.floor((sec % 3600) / 60)
  return h ? `${h} 小时 ${m} 分` : `${Math.max(m, 1)} 分钟`
}

function fmtDay(iso?: string) {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const sameYear = d.getFullYear() === new Date().getFullYear()
  return d.toLocaleDateString('zh-CN', sameYear ? { month: 'numeric', day: 'numeric' } : { year: 'numeric', month: 'numeric', day: 'numeric' })
}

function SourceRow({ s, active, onPick }: { s: PodcastSource; active: boolean; onPick: () => void }) {
  return (
    <li>
      <button
        type="button"
        onClick={onPick}
        className={`flex w-full items-center gap-2 px-3 py-2 text-left text-[13px] ${active ? 'bg-surface-strong font-medium text-ink' : 'text-body hover:bg-surface-strong/60'}`}
      >
        <Mic className="h-3.5 w-3.5 shrink-0 text-muted" />
        <span className="min-w-0 flex-1 truncate" title={s.name}>
          {s.name}
        </span>
        {s.episodes ? <span className="shrink-0 text-[11px] text-muted">{s.episodes}</span> : null}
        {s.language && s.language !== 'zh' && <span className="shrink-0 text-[10.5px] uppercase text-muted-soft">{s.language}</span>}
      </button>
    </li>
  )
}

export function PodcastPicker({ onAdded }: { onAdded: (articleId: string) => void }) {
  const [q, setQ] = useState('')
  const [lists, setLists] = useState<{ subscribed: PodcastSource[]; catalog: PodcastSource[] } | null>(null)
  const [listErr, setListErr] = useState('')
  const [src, setSrc] = useState<PodcastSource | null>(null)
  const [eps, setEps] = useState<{ title: string; episodes: PodcastEpisode[] } | null>(null)
  const [epsErr, setEpsErr] = useState('')
  const [epsLoading, setEpsLoading] = useState(false)
  const [busy, setBusy] = useState('')
  const [studyErr, setStudyErr] = useState('')
  const reqSeq = useRef(0)

  useEffect(() => {
    let live = true
    const t = window.setTimeout(
      () => {
        videoApi
          .podcasts(q.trim())
          .then((r) => {
            if (!live) return
            setLists(r)
            setListErr('')
          })
          .catch((e: unknown) => live && setListErr(e instanceof Error ? e.message : '读取播客列表失败'))
      },
      q ? 250 : 0,
    )
    return () => {
      live = false
      window.clearTimeout(t)
    }
  }, [q])

  const pick = async (s: PodcastSource) => {
    const seq = ++reqSeq.current
    setSrc(s)
    setEps(null)
    setEpsErr('')
    setStudyErr('')
    setEpsLoading(true)
    try {
      const r = await videoApi.episodes(s.feed_id ? { feed_id: s.feed_id } : { url: s.url })
      if (seq === reqSeq.current) setEps(r)
    } catch (e: unknown) {
      if (seq === reqSeq.current) setEpsErr(e instanceof Error ? e.message : '读取单集失败')
    } finally {
      if (seq === reqSeq.current) setEpsLoading(false)
    }
  }

  const study = async (ep: PodcastEpisode) => {
    if (ep.study_id) {
      onAdded(ep.study_id)
      return
    }
    setBusy(ep.audio)
    setStudyErr('')
    try {
      const r = await videoApi.study(
        ep.article_id
          ? { article_id: ep.article_id }
          : { url: ep.audio, title: ep.title, author: eps?.title || src?.name, image: ep.image, duration_s: ep.duration_s, page: ep.url },
      )
      onAdded(r.article.id)
    } catch (e: unknown) {
      setStudyErr(e instanceof Error ? e.message : '加入学习失败')
    } finally {
      setBusy('')
    }
  }

  const sources = (
    <div className="flex min-h-0 flex-col gap-2">
      <label className="relative block">
        <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
        <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索播客" className="ui-input ui-input-sm w-full pl-8" aria-label="搜索播客" />
      </label>
      {listErr && (
        <Notice tone="error" icon={AlertTriangle}>
          {listErr}
        </Notice>
      )}
      <div className="max-h-[400px] min-h-[200px] overflow-y-auto rounded-md border border-hairline">
        {!lists ? (
          <div className="flex justify-center py-8 text-muted">
            <Loader2 className="h-4 w-4 animate-spin" />
          </div>
        ) : lists.subscribed.length + lists.catalog.length === 0 ? (
          <div className="px-3 py-8 text-center text-[12px] text-muted">没有匹配的播客</div>
        ) : (
          <>
            {lists.subscribed.length > 0 && (
              <>
                <div className="px-3 pb-1 pt-2 text-[11px] font-medium text-muted">已订阅</div>
                <ul>
                  {lists.subscribed.map((s) => (
                    <SourceRow key={s.feed_id} s={s} active={src?.url === s.url} onPick={() => pick(s)} />
                  ))}
                </ul>
              </>
            )}
            {lists.catalog.length > 0 && (
              <>
                <div className="px-3 pb-1 pt-2 text-[11px] font-medium text-muted">播客目录</div>
                <ul>
                  {lists.catalog.map((s) => (
                    <SourceRow key={s.url} s={s} active={src?.url === s.url} onPick={() => pick(s)} />
                  ))}
                </ul>
              </>
            )}
          </>
        )}
      </div>
    </div>
  )

  const episodes = !src ? (
    <div className="flex min-h-[240px] items-center justify-center rounded-md border border-dashed border-hairline px-4 text-center text-[12.5px] leading-relaxed text-muted">
      选择左侧的播客，挑一集加入学习。目录里的播客不用订阅，只有选中的那一集会被加入。
    </div>
  ) : (
    <div className="flex min-h-0 flex-col gap-2">
      <div className="flex items-center gap-1.5">
        <button type="button" className="ui-btn ui-btn-sm sm:hidden" onClick={() => setSrc(null)} aria-label="返回播客列表">
          <ChevronLeft className="h-3.5 w-3.5" />
        </button>
        <div className="min-w-0 flex-1 truncate text-[13px] font-medium text-ink">{eps?.title || src.name}</div>
        <span className="shrink-0 text-[11.5px] text-muted">最近几集</span>
      </div>
      {studyErr && (
        <Notice tone="error" icon={AlertTriangle}>
          {studyErr}
        </Notice>
      )}
      {epsLoading ? (
        <div className="space-y-2.5 rounded-md border border-hairline p-3">
          {Array.from({ length: 5 }, (_, i) => (
            <div key={i} className="space-y-1.5">
              <div className="ui-skeleton h-3.5 w-3/4" />
              <div className="ui-skeleton h-3 w-1/3" />
            </div>
          ))}
        </div>
      ) : epsErr ? (
        <Notice tone="error" icon={AlertTriangle}>
          {epsErr}
        </Notice>
      ) : !eps || eps.episodes.length === 0 ? (
        <EmptyState icon={Mic} title="没有带音频的单集" />
      ) : (
        <ul className="max-h-[400px] divide-y divide-hairline-soft overflow-y-auto rounded-md border border-hairline">
          {eps.episodes.map((ep) => (
            <li key={ep.audio} className="flex items-center gap-3 px-3 py-2.5">
              <div className="min-w-0 flex-1">
                <div className="line-clamp-2 text-[13px] text-ink" title={ep.title}>
                  {ep.title}
                </div>
                <div className="mt-0.5 flex gap-2 text-[11.5px] text-muted">
                  {fmtDay(ep.published_at) && <span>{fmtDay(ep.published_at)}</span>}
                  {fmtLen(ep.duration_s) && <span>{fmtLen(ep.duration_s)}</span>}
                </div>
              </div>
              <button
                type="button"
                className={`ui-btn ui-btn-sm shrink-0 ${ep.study_id ? '' : 'ui-btn-primary'}`}
                disabled={Boolean(busy)}
                onClick={() => study(ep)}
              >
                {busy === ep.audio ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <GraduationCap className="h-3.5 w-3.5" />}
                {ep.study_id ? '打开' : '学习'}
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  )

  return (
    <div className="grid gap-3 sm:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
      <div className={src ? 'hidden sm:block' : ''}>{sources}</div>
      <div className={src ? '' : 'hidden sm:block'}>{episodes}</div>
    </div>
  )
}
