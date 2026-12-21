import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { ChevronLeft, ExternalLink, FileText, Loader2, NotebookPen, Star } from 'lucide-react'
import { useShell } from '../shell/context'
import { articleTitle, rssApi, type ArticleDetail } from '@workbench-modules/rss/api'
import { articleFragment } from '@workbench-modules/rss/articleHtml'
import { goMobile } from './route'

function ArticleBody({ html }: { html: string }) {
  const ref = useRef<HTMLDivElement | null>(null)
  useLayoutEffect(() => {
    ref.current?.replaceChildren(articleFragment(html))
  }, [html])
  return <div ref={ref} className="note-prose rss-prose mobile-article" />
}

/** Bodies shorter than this are usually feed excerpts: offer to fetch the full text. */
const SHORT_BODY = 400

function plainLength(html: string): number {
  return (new DOMParser().parseFromString(html, 'text/html').body.textContent || '').trim().length
}

/** One article, sized for reading on a phone; opening it marks it read. */
export function ArticlePage({ id }: { id: string }) {
  const { notify } = useShell()
  const [a, setA] = useState<ArticleDetail | null>(null)
  const [err, setErr] = useState('')
  const [fetching, setFetching] = useState(false)
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    let alive = true
    rssApi.article(id).then(
      (d) => {
        if (!alive) return
        setA(d)
        if (!d.read) rssApi.setState(id, { read: true }).catch(() => {})
      },
      (e) => alive && setErr(e.message),
    )
    return () => {
      alive = false
    }
  }, [id])

  const back = () => {
    if (window.history.length > 1) window.history.back()
    else goMobile({ page: 'read', tab: 'articles' })
  }

  const toggleStar = async () => {
    if (!a) return
    const starred = !a.starred
    setA({ ...a, starred })
    try {
      await rssApi.setState(id, { starred })
    } catch (e: any) {
      setA({ ...a, starred: !starred })
      notify(e.message || '操作失败', true)
    }
  }

  const fullText = async () => {
    setFetching(true)
    try {
      const r = await rssApi.fullText(id)
      setA((cur) => (cur ? { ...cur, body: r.body, full_text: true } : cur))
    } catch (e: any) {
      notify(e.message || '抓取全文失败', true)
    } finally {
      setFetching(false)
    }
  }

  const toNote = async () => {
    setSaving(true)
    try {
      const n = await rssApi.toNote(id)
      notify(`已存为笔记：${n.title}`)
      goMobile({ page: 'note', id: n.id })
    } catch (e: any) {
      notify(e.message || '存为笔记失败', true)
    } finally {
      setSaving(false)
    }
  }

  const published = a?.published_at || a?.sort_at

  return (
    <div className="flex min-h-full flex-col">
      <div className="sticky top-0 z-20 -mx-4 mb-3 flex items-center justify-between gap-1 border-b border-hairline-soft bg-canvas/95 px-2 py-1.5 backdrop-blur">
        <button type="button" onClick={back} className="ui-btn ui-btn-ghost h-10 px-2" aria-label="返回文章列表">
          <ChevronLeft className="h-5 w-5" /> 阅读
        </button>
        {a && (
          <div className="flex items-center">
            <button type="button" onClick={toggleStar} className="ui-btn ui-btn-ghost h-10 w-10 px-0" aria-label={a.starred ? '取消星标' : '星标'} aria-pressed={a.starred}>
              <Star className={`h-5 w-5 ${a.starred ? 'fill-current text-tone-warn' : ''}`} />
            </button>
            <button type="button" onClick={toNote} disabled={saving} className="ui-btn ui-btn-ghost h-10 w-10 px-0" aria-label="存为笔记">
              {saving ? <Loader2 className="h-5 w-5 animate-spin" /> : <NotebookPen className="h-5 w-5" />}
            </button>
            {a.url && (
              <a href={a.url} target="_blank" rel="noopener noreferrer" className="ui-btn ui-btn-ghost h-10 w-10 px-0" aria-label="打开原文">
                <ExternalLink className="h-5 w-5" />
              </a>
            )}
          </div>
        )}
      </div>

      {err ? (
        <div className="rounded-lg bg-tone-error-soft px-3 py-2 text-[13px] text-tone-error">加载失败：{err}</div>
      ) : !a ? (
        <div className="flex justify-center py-10 text-muted">
          <Loader2 className="h-5 w-5 animate-spin" />
        </div>
      ) : (
        <article className="pb-10">
          <h1 className="text-[22px] font-semibold leading-snug tracking-[-0.01em] text-ink">{articleTitle(a)}</h1>
          <div className="mt-2 text-[13px] text-muted">
            {a.feed_title}
            {a.author ? ` · ${a.author}` : ''}
            {published ? ` · ${new Date(published).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })}` : ''}
          </div>
          {a.body ? <div className="mt-4"><ArticleBody html={a.body} /></div> : a.summary ? <p className="mt-4 text-[16px] leading-relaxed text-body">{a.summary}</p> : null}
          {!a.full_text && a.url && plainLength(a.body || a.summary) < SHORT_BODY && (
            <button type="button" onClick={fullText} disabled={fetching} className="ui-btn mt-5 w-full justify-center">
              {fetching ? <Loader2 className="h-4 w-4 animate-spin" /> : <FileText className="h-4 w-4" />}
              {a.full_error ? `抓取全文（上次失败：${a.full_error}）` : '抓取全文'}
            </button>
          )}
        </article>
      )}
    </div>
  )
}
