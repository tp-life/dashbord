import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { ArrowLeft, Bookmark, BookmarkCheck, BookOpen, Circle, CircleDot, ExternalLink, FileDown, Highlighter, Languages, Loader2, RotateCcw, Square, Star, Trash2 } from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { CollectButton } from '../collect/Button'
import { useViewLater } from '../../shell/later'
import { EpisodePlayerCard } from '../../components/AudioDock'
import { EmptyState } from '../../ui/kit'
import { formatTime } from '../../api'
import { renderMarkdown } from '@workbench-modules/notes/markdown'
import { streamSSE } from '../ai/api'
import { articleFragment } from './articleHtml'
import { restorePosition, savePosition } from './position'
import { useArticleMarks } from './useArticleMarks'
import { articleSource, registerListenFromHere } from './listen/article'
import { narrator, type SpeechAnchor } from './listen/narrator'
import { ListenBar, ListenButton } from './listen/ListenBar'
import { articleTitle, rssApi, type ArticleDetail, type ReadingVersion, type RSSSettings, type VersionResult } from './api'

function ArticleBody({ html, onReady }: { html: string; onReady?: (el: HTMLElement) => void }) {
  const ref = useRef<HTMLDivElement | null>(null)
  useLayoutEffect(() => {
    if (!ref.current) return
    ref.current.replaceChildren(articleFragment(html))
    onReady?.(ref.current)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [html])
  return <div ref={ref} className="note-prose rss-prose" />
}

const VERSION_LABEL: Record<ReadingVersion, string> = { original: '原文', translation: '译文', rewrite: '改写' }

/** Right column: the open article. */
export function Reader({
  id,
  settings,
  onBack,
  onState,
  toolbarExtra,
  aside,
  versions,
  onBodyReady,
  onOpenAISettings,
  onDeleted,
  onAsk,
}: {
  id: string
  settings: RSSSettings
  onBack: () => void
  /** The article's read / starred state changed here. */
  onState: (id: string, s: { read?: boolean; starred?: boolean }) => void
  /** Extra toolbar buttons (AI, save to note). */
  toolbarExtra?: (a: ArticleDetail, version: VersionResult | null) => ReactNode
  /** A side panel next to the article (AI companion). */
  aside?: ReactNode
  /** Reading versions offered besides the original (AI translation is added by the caller). */
  versions?: (a: ArticleDetail) => ReadingVersion[]
  onBodyReady?: (el: HTMLElement, a: ArticleDetail) => void
  onOpenAISettings?: () => void
  /** A pushed article was deleted here. */
  onDeleted?: (id: string) => void
  /** Ask the AI companion about a highlight. */
  onAsk?: (quote: string) => void
}) {
  const { notify, confirm } = useShell()
  const { isLater, toggleLater } = useViewLater()
  const collectOn = useFeatures().enabled('collect')
  const [a, setA] = useState<ArticleDetail | null>(null)
  const [err, setErr] = useState('')
  const [version, setVersion] = useState<ReadingVersion>('original')
  const [ver, setVer] = useState<VersionResult | null>(null)
  const [verBusy, setVerBusy] = useState(false)
  const [fetching, setFetching] = useState(false)
  const [gen, setGen] = useState<{ text: string; busy: boolean; error?: string } | null>(null)
  const genAbort = useRef<AbortController | null>(null)
  const scroller = useRef<HTMLDivElement | null>(null)
  const bodyEl = useRef<HTMLElement | null>(null)
  const [bodySeq, setBodySeq] = useState(0)
  const pickSeq = useRef(0)
  const [resumed, setResumed] = useState(false)
  const stopRestore = useRef<(() => void) | null>(null)
  const saveTimer = useRef(0)
  const posKey = `${id}:${version}`
  /** The text came back where it was left; restored once per reading version. */
  const restoreOnce = (el: HTMLElement) => {
    stopRestore.current?.()
    // On the first render the scroller's ref is not attached yet when the body reports ready.
    const sc = el.closest<HTMLElement>('[data-rss-scroll]')
    stopRestore.current = sc ? restorePosition(posKey, sc, el) : null
    setResumed(!!stopRestore.current)
  }
  const onScroll = () => {
    window.clearTimeout(saveTimer.current)
    saveTimer.current = window.setTimeout(() => {
      if (scroller.current && bodyEl.current?.isConnected) savePosition(posKey, scroller.current, bodyEl.current)
    }, 400)
  }
  useEffect(() => {
    if (!resumed) return
    const t = window.setTimeout(() => setResumed(false), 6000)
    return () => window.clearTimeout(t)
  }, [resumed])
  useEffect(
    () => () => {
      window.clearTimeout(saveTimer.current)
      stopRestore.current?.()
    },
    [],
  )
  const listenFrom = useRef<(r: Range) => boolean>(() => false)
  useEffect(() => {
    registerListenFromHere((r) => listenFrom.current(r))
    return () => registerListenFromHere(null)
  }, [])
  useEffect(() => () => genAbort.current?.abort(), [])

  /** Streams an AI translation of the whole article; the server caches it. */
  const translate = async (force = false) => {
    if (!a) return
    genAbort.current?.abort()
    const ctl = new AbortController()
    genAbort.current = ctl
    let acc = ''
    setGen({ text: '', busy: true })
    try {
      const r = await streamSSE(`/api/rss/articles/${a.id}/generate/translation${force ? '?force=1' : ''}`, undefined, (d) => {
        acc += d
        setGen({ text: acc, busy: true })
      }, ctl.signal)
      setGen(null)
      setVer({ version: 'translation', title: a.title_zh || a.title, body: renderMarkdown(acc), source: 'ai', model: r.model })
    } catch (e: any) {
      if (e.name === 'AbortError') setGen(null)
      else setGen({ text: acc, busy: false, error: e.message })
    }
  }

  useEffect(() => {
    let alive = true
    setA(null)
    setErr('')
    setVer(null)
    setVersion('original')
    rssApi.article(id).then(
      (d) => {
        if (!alive) return
        if (d.feed_kind === 'qiaomu') {
          setVersion('rewrite')
          setVerBusy(true)
        }
        setA(d)
        // Opened through a link (home widget, search): count it as read too.
        if (!d.read) {
          setA({ ...d, read: true })
          rssApi.setState(d.id, { read: true }).then(() => onState(d.id, { read: true }), () => {})
        }
        // Qiaomu articles open in the rewrite when one exists.
        if (d.feed_kind === 'qiaomu') pick(d, 'rewrite', true)
      },
      (e) => alive && setErr(e.message),
    )
    return () => {
      alive = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id])

  const pick = async (d: ArticleDetail, v: ReadingVersion, quiet = false) => {
    genAbort.current?.abort()
    const seq = ++pickSeq.current
    window.clearTimeout(saveTimer.current)
    setGen(null)
    setVersion(v)
    if (v === 'original') {
      setVer(null)
      setVerBusy(false)
      return
    }
    setVerBusy(true)
    try {
      const r = await rssApi.version(d.id, v)
      if (seq !== pickSeq.current) return
      if (r.missing && v === 'translation' && !quiet) setVer(r)
      else if (r.missing) {
        if (!quiet) notify(`这篇文章还没有${VERSION_LABEL[v]}`, true)
        setVersion('original')
        setVer(null)
      } else setVer(r)
    } catch (e: any) {
      if (seq !== pickSeq.current) return
      if (!quiet) notify(`读取${VERSION_LABEL[v]}失败：` + e.message, true)
      setVersion('original')
      setVer(null)
    } finally {
      if (seq === pickSeq.current) setVerBusy(false)
    }
  }

  const toggleStar = async () => {
    if (!a) return
    const starred = !a.starred
    setA({ ...a, starred })
    try {
      await rssApi.setState(a.id, { starred })
      onState(a.id, { starred })
    } catch (e: any) {
      setA({ ...a })
      notify('操作失败：' + e.message, true)
    }
  }
  const toggleRead = async () => {
    if (!a) return
    const read = !a.read
    setA({ ...a, read })
    try {
      await rssApi.setState(a.id, { read })
      onState(a.id, { read })
    } catch (e: any) {
      notify('操作失败：' + e.message, true)
    }
  }
  const removePushed = () => {
    if (!a) return
    confirm({
      title: `删除「${a.title}」？`,
      description: '推送过来的文章删除后无法恢复，其他设备上也会一起删除。',
      confirmLabel: '删除',
      danger: true,
      onConfirm: async () => {
        try {
          await rssApi.removeArticle(a.id)
          notify('已删除')
          onDeleted?.(a.id)
        } catch (e: any) {
          notify('删除失败：' + e.message, true)
        }
      },
    })
  }
  const refetch = async () => {
    if (!a) return
    setFetching(true)
    try {
      const r = await rssApi.fullText(a.id)
      setA({ ...a, body: r.body, full_text: true, full_error: '' })
      setVersion('original')
      setVer(null)
      notify('已从原网页提取全文')
    } catch (e: any) {
      notify('提取全文失败：' + e.message, true)
    } finally {
      setFetching(false)
    }
  }

  const marks = useArticleMarks({
    article: a,
    version,
    body: bodyEl,
    bodySeq,
    scroller,
    busy: !a || verBusy || !!gen,
    onVersion: (v) => a && void pick(a, v),
    onJump: () => {
      stopRestore.current?.()
      setResumed(false)
    },
    onAsk,
  })

  if (err) return <div className="flex h-full items-center justify-center p-8 text-[13px] text-tone-error">{err}</div>
  if (!a)
    return (
      <div className="mx-auto w-full max-w-[720px] space-y-3 p-5 sm:p-10" aria-busy="true">
        <div className="ui-skeleton h-7 w-3/4" />
        <div className="ui-skeleton h-4 w-1/3" />
        <div className="ui-skeleton mt-6 h-4 w-full" />
        <div className="ui-skeleton h-4 w-full" />
        <div className="ui-skeleton h-4 w-2/3" />
      </div>
    )

  const offered: ReadingVersion[] = ['original', ...(versions ? versions(a) : a.feed_kind === 'qiaomu' ? (['translation', 'rewrite'] as ReadingVersion[]) : (['translation'] as ReadingVersion[]))]
  const title = ver?.title || (version === 'original' ? a.title : articleTitle(a))
  const body = ver?.body ?? a.body
  const makeListen = (from?: Range) =>
    bodyEl.current
      ? articleSource({ key: `article:${a.id}`, title, byline: [a.feed_title, a.author].filter(Boolean).join('，'), body: bodyEl.current, scroller: scroller.current, from })
      : null
  const attachListen = (resume: SpeechAnchor) =>
    bodyEl.current?.isConnected
      ? articleSource({ key: `article:${a.id}`, title, byline: [a.feed_title, a.author].filter(Boolean).join('，'), body: bodyEl.current, scroller: scroller.current, resume })
      : null
  listenFrom.current = (r: Range) => {
    if (!bodyEl.current?.contains(r.startContainer)) return false
    const src = makeListen(r)
    if (src) void narrator.start(src)
    return !!src
  }
  const width = settings.width === 'wide' ? 'max-w-[920px]' : 'max-w-[720px]'

  return (
    <div className="relative flex h-full min-w-0">
      <article className="note-sheet relative flex h-full min-w-0 flex-1 flex-col" data-theme={settings.theme}>
        <div className="no-scrollbar flex h-11 shrink-0 items-center gap-1 overflow-x-auto border-b border-[color:var(--np-line)] px-2 sm:px-3">
          <button type="button" className="ui-icon-btn shrink-0 xl:hidden" aria-label="返回列表" onClick={onBack}>
            <ArrowLeft className="h-4 w-4" />
          </button>
          {offered.length > 1 && (
            <div className="inline-flex h-7 shrink-0 items-center rounded-md border border-hairline bg-surface-sunken p-0.5 text-[12px]" role="tablist" aria-label="阅读版本">
              {offered.map((v) => (
                <button
                  key={v}
                  type="button"
                  role="tab"
                  aria-selected={version === v}
                  onClick={() => pick(a, v)}
                  className={`h-full whitespace-nowrap rounded-[5px] px-2 sm:px-2.5 ${version === v ? 'bg-canvas font-medium text-ink shadow-sm' : 'text-muted hover:text-ink'}`}
                >
                  {VERSION_LABEL[v]}
                </button>
              ))}
            </div>
          )}
          {verBusy && <Loader2 className="ml-1 h-3.5 w-3.5 shrink-0 animate-spin text-muted" />}
          <div className="ml-auto flex shrink-0 items-center gap-0.5">
            <ListenButton sourceKey={`article:${a.id}`} className="ui-icon-btn" make={() => makeListen()} />
            <button type="button" className={`ui-icon-btn ${marks.open ? 'text-primary' : ''}`} onClick={marks.toggle} title={marks.count ? `划线（${marks.count}）` : '划线'} aria-label="划线列表" aria-pressed={marks.open}>
              <Highlighter className={`h-4 w-4 ${marks.count && !marks.open ? 'text-tone-warn' : ''}`} />
            </button>
            {toolbarExtra?.(a, ver)}
            <button
              type="button"
              className={`ui-icon-btn ${isLater(a.id) ? 'bg-primary-soft text-primary-ink' : ''}`}
              onClick={() => void toggleLater(a.id, a.audio ? '稍后播放' : '稍后阅读')}
              title={isLater(a.id) ? '已在稍后查看（点击移出）' : a.audio ? '加入稍后播放（多端同步）' : '加入稍后阅读（多端同步）'}
              aria-label={isLater(a.id) ? '移出稍后查看' : a.audio ? '加入稍后播放' : '加入稍后阅读'}
              aria-pressed={isLater(a.id)}
            >
              {isLater(a.id) ? <BookmarkCheck className="h-4 w-4" /> : <Bookmark className="h-4 w-4" />}
            </button>
            {collectOn ? (
              <CollectButton rssArticleId={a.id} className="ui-icon-btn" />
            ) : (
              <button type="button" className="ui-icon-btn" onClick={toggleStar} title={a.starred ? '取消收藏 (s)' : '收藏 (s)'} aria-label={a.starred ? '取消收藏' : '收藏'} aria-pressed={a.starred}>
                <Star className={`h-4 w-4 ${a.starred ? 'fill-current text-tone-warn' : ''}`} />
              </button>
            )}
            <button type="button" className="ui-icon-btn" onClick={toggleRead} title={a.read ? '标为未读 (m)' : '标为已读 (m)'} aria-label={a.read ? '标为未读' : '标为已读'}>
              {a.read ? <Circle className="h-4 w-4" /> : <CircleDot className="h-4 w-4 text-primary" />}
            </button>
            {a.feed_kind === 'push' && (
              <button type="button" className="ui-icon-btn" onClick={removePushed} title="删除这篇推送文章" aria-label="删除">
                <Trash2 className="h-4 w-4" />
              </button>
            )}
            {a.url && a.feed_kind !== 'push' && (
              <button type="button" className="ui-icon-btn" onClick={refetch} disabled={fetching} title="从原网页重新提取全文" aria-label="提取全文">
                {fetching ? <Loader2 className="h-4 w-4 animate-spin" /> : <FileDown className="h-4 w-4" />}
              </button>
            )}
            {a.url && (
              <a className="ui-icon-btn" href={a.url} target="_blank" rel="noopener noreferrer" title="打开原文 (o)" aria-label="打开原文">
                <ExternalLink className="h-4 w-4" />
              </a>
            )}
          </div>
        </div>
        {resumed && (
          <div className="pointer-events-none absolute inset-x-0 top-14 z-10 flex justify-center">
            <div className="pointer-events-auto flex items-center gap-2 rounded-full border border-hairline bg-canvas px-3 py-1 text-[12px] text-muted shadow-md">
              已回到上次读到的位置
              <button
                type="button"
                className="font-medium text-primary hover:underline"
                onClick={() => {
                  stopRestore.current?.()
                  scroller.current?.scrollTo({ top: 0 })
                  setResumed(false)
                }}
              >
                回到开头
              </button>
            </div>
          </div>
        )}
        <div ref={scroller} onScroll={onScroll} className="min-h-0 flex-1 overflow-y-auto" data-rss-scroll>
          <div className={`mx-auto w-full ${width} px-4 pb-20 pt-5 sm:px-8 sm:pb-24 sm:pt-8`} style={{ fontSize: settings.font_size }}>
            <h1 className="text-[1.6em] font-semibold leading-snug" style={{ fontFamily: 'var(--np-font)', color: 'var(--np-fg)' }}>
              {title}
            </h1>
            {version === 'original' && a.title_zh && a.title_zh !== a.title && <div className="mt-1 text-[0.95em]" style={{ color: 'var(--np-muted)' }}>{a.title_zh}</div>}
            <div className="mt-3 flex flex-wrap items-center gap-x-2 gap-y-1 text-[12px]" style={{ color: 'var(--np-muted)' }}>
              <span className="font-medium">{a.feed_title}</span>
              {a.author && <span>· {a.author}</span>}
              {a.published_at && <span>· {formatTime(a.published_at)}</span>}
              {version === 'original' && a.full_text && <span className="rounded bg-surface-strong px-1.5 text-[11px] text-muted">已提取全文</span>}
              {ver?.source === 'qiaomu' && <span className="rounded bg-surface-strong px-1.5 text-[11px] text-muted">乔木{VERSION_LABEL[version]}</span>}
              {ver?.source === 'ai' && (
                <span className="inline-flex items-center gap-1 rounded bg-surface-strong px-1.5 text-[11px] text-muted">
                  AI {VERSION_LABEL[version]}
                  {ver.model ? ` · ${ver.model}` : ''}
                  {version === 'translation' && (
                    <button type="button" title="重新翻译" aria-label="重新翻译" className="hover:text-ink" onClick={() => translate(true)}>
                      <RotateCcw className="h-3 w-3" />
                    </button>
                  )}
                </span>
              )}
            </div>
            {a.audio && <EpisodePlayerCard article={a} />}
            <div className="mt-6" style={{ fontSize: '1em' }}>
              {gen ? (
                <div>
                  {gen.text ? <div className="note-prose rss-prose" dangerouslySetInnerHTML={{ __html: renderMarkdown(gen.text) }} /> : null}
                  {gen.busy && (
                    <div className="mt-4 flex items-center gap-2 text-[12px]" style={{ color: 'var(--np-muted)' }}>
                      <Loader2 className="h-3.5 w-3.5 animate-spin" /> AI 正在翻译…
                      <button type="button" className="inline-flex items-center gap-1 underline" onClick={() => genAbort.current?.abort()}>
                        <Square className="h-3 w-3" /> 停止
                      </button>
                    </div>
                  )}
                  {gen.error && (
                    <div className="mt-4 rounded-md bg-tone-error-soft px-3 py-2 text-[12px] text-tone-error">
                      翻译失败：{gen.error}
                      {onOpenAISettings && (
                        <button type="button" className="ml-2 underline" onClick={onOpenAISettings}>
                          AI 设置
                        </button>
                      )}
                    </div>
                  )}
                </div>
              ) : ver?.missing ? (
                <div className="rounded-md border border-dashed border-hairline px-4 py-10 text-center">
                  <p className="text-[13px]" style={{ color: 'var(--np-muted)' }}>
                    这篇文章还没有译文。
                  </p>
                  <button type="button" className="ui-btn ui-btn-primary mt-3" onClick={() => translate()}>
                    <Languages className="h-3.5 w-3.5" /> 用 AI 翻译全文
                  </button>
                </div>
              ) : verBusy && version !== 'original' ? (
                <div className="space-y-3" aria-busy="true">
                  <div className="ui-skeleton h-4 w-full" />
                  <div className="ui-skeleton h-4 w-full" />
                  <div className="ui-skeleton h-4 w-2/3" />
                </div>
              ) : body ? (
                <ArticleBody
                  html={body}
                  onReady={(el) => {
                    bodyEl.current = el
                    setBodySeq((n) => n + 1)
                    restoreOnce(el)
                    onBodyReady?.(el, a)
                  }}
                />
              ) : (
                <div className="rounded-md border border-dashed border-hairline px-4 py-8 text-center text-[13px] text-muted">
                  订阅源没有提供正文{a.full_error ? `，提取全文也失败了（${a.full_error}）` : ''}。
                  {a.url && (
                    <a href={a.url} target="_blank" rel="noopener noreferrer" className="ml-1 text-primary hover:underline">
                      打开原文
                    </a>
                  )}
                </div>
              )}
            </div>
            {version === 'original' && a.full_error && body && (
              <p className="mt-8 text-[12px]" style={{ color: 'var(--np-muted)' }}>
                提取全文失败：{a.full_error}，显示的是订阅源提供的内容。
              </p>
            )}
          </div>
        </div>
        <ListenBar sourceKey={`article:${a.id}`} attach={attachListen} />
        {marks.popups}
      </article>
      {marks.panel}
      {aside}
    </div>
  )
}

export function ReaderEmpty() {
  return (
    <div className="flex h-full items-center justify-center bg-canvas">
      <EmptyState icon={BookOpen} title="选择一篇文章" description="j / k 切换上下篇，s 收藏，o 打开原文，r 刷新。" />
    </div>
  )
}
