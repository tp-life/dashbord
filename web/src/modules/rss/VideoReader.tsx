import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import {
  AlertTriangle,
  ArrowDownToLine,
  ArrowLeft,
  Bookmark,
  BookmarkCheck,
  ExternalLink,
  Languages,
  Layers,
  Mic,
  Loader2,
  Maximize2,
  NotebookPen,
  PictureInPicture2,
  Play,
  RefreshCw,
  Sparkles,
  Star,
  Video,
} from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { CollectButton } from '../collect/Button'
import { collectApi, openCollectItem } from '../collect/api'
import { useViewLater } from '../../shell/later'
import { useVideoPlayer, type VideoPlatform, type VideoTrack } from '../../shell/video'
import { useAudioPlayer } from '../../shell/audio'
import { EpisodePlayerCard } from '../../components/AudioDock'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { PodcastPicker } from './PodcastPicker'
import { WebMediaPlayer, type WebMediaHandle } from './WebMediaPlayer'
import { Dialog, Field } from '../../ui/forms'
import { Card, EmptyState, Notice, Pill, SearchField, Segmented } from '../../ui/kit'
import { articleTitle, quoteMarkdown, rssApi, videoApi, type ArticleDetail, type Feed, type RSSSettings, type VideoSubtitleSeg, type VideoSummary } from './api'
import { streamEvents } from '../ai/api'
import { VideoSearchPanel } from './VideoSearchPanel'

function fmtSec(sec: number): string {
  const s = Math.max(0, Math.floor(sec))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const sc = s % 60
  return h > 0
    ? `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}:${String(sc).padStart(2, '0')}`
    : `${String(m).padStart(2, '0')}:${String(sc).padStart(2, '0')}`
}

export function VideoReader({
  id,
  onBack,
  onState,
  onQuote,
  onCompanion,
  aside,
}: {
  id: string
  onBack: () => void
  onState: (id: string, patch: { read?: boolean; starred?: boolean }) => void
  onQuote: (md: string, title: string) => void
  onCompanion: () => void
  aside?: ReactNode
}) {
  const { notify } = useShell()
  const { enabled } = useFeatures()
  const videoPlayer = useVideoPlayer()
  const audioPlayer = useAudioPlayer()
  const nativeVideoRef = useRef<HTMLVideoElement | null>(null)
  const webPlayerRef = useRef<WebMediaHandle | null>(null)
  const [transcribing, setTranscribing] = useState(false)
  const { isLater, toggleLater } = useViewLater()
  const [article, setArticle] = useState<ArticleDetail | null>(null)
  const [tab, setTab] = useState<'summary' | 'chapters' | 'subtitles'>('summary')
  const [subStatus, setSubStatus] = useState<'loading' | 'ok' | 'none' | 'error'>('loading')
  const [subErr, setSubErr] = useState('')
  const [subLang, setSubLang] = useState('')
  const [segments, setSegments] = useState<VideoSubtitleSeg[]>([])
  const [subQuery, setSubQuery] = useState('')
  // Bilingual subtitles (clipper §3.7): translations by segment index; view and target language are
  // 阅读 settings (synced).
  const [rssSettings, setRssSettings] = useState<RSSSettings | null>(null)
  const [trans, setTrans] = useState<Record<number, string>>({})
  const [transDone, setTransDone] = useState(false)
  const [transBusy, setTransBusy] = useState(false)
  const transAbort = useRef<AbortController | null>(null)
  const subView = rssSettings?.subtitle_view || ''
  const subTarget = rssSettings?.subtitle_target || 'zh-CN'
  const [summary, setSummary] = useState<VideoSummary | null>(null)
  const [sumLoading, setSumLoading] = useState(false)
  const [savingNote, setSavingNote] = useState(false)
  const [cardsOpen, setCardsOpen] = useState(false)
  const scrollRef = useRef<HTMLDivElement | null>(null)
  const slotRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    setArticle(null)
    setSummary(null)
    setSubStatus('loading')
    rssApi
      .article(id)
      .then((a) => {
        setArticle(a)
        if (!a.read) {
          rssApi.setState(a.id, { read: true }).catch(() => {})
          onState(a.id, { read: true })
        }
      })
      .catch(() => {})
    videoApi
      .subtitles(id)
      .then((res) => {
        setSubStatus(res.status)
        setSubLang(res.lang || '')
        setSubErr(res.error || '')
        setSegments(res.segments || [])
      })
      .catch((e: Error) => {
        setSubStatus('error')
        setSubErr(e.message)
      })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id])

  useEffect(() => {
    rssApi.settings().then(setRssSettings, () => {})
  }, [])

  useEffect(() => {
    transAbort.current?.abort()
    setTrans({})
    setTransDone(false)
    setTransBusy(false)
    if (subStatus !== 'ok') return
    videoApi.translation(id, subTarget).then(
      (r) => {
        setTrans(Object.fromEntries(r.segments.map((x) => [x.i, x.text])))
        setTransDone(r.done)
      },
      () => {},
    )
  }, [id, subStatus, subTarget, segments])

  const setSubView = (v: '' | 'translated' | 'bilingual') => {
    if (!rssSettings) return
    const next = { ...rssSettings, subtitle_view: v }
    setRssSettings(next)
    rssApi.saveSettings(next).catch(() => {})
  }

  const translate = async (force = false) => {
    transAbort.current?.abort()
    const ctl = new AbortController()
    transAbort.current = ctl
    setTransBusy(true)
    if (force) setTrans({})
    if (!subView) setSubView('bilingual')
    try {
      let complete = false
      await streamEvents(
        `/api/rss/articles/${encodeURIComponent(id)}/video/translate?lang=${encodeURIComponent(subTarget)}${force ? '&force=1' : ''}`,
        (ev) => {
          if (ev.segments) setTrans((t) => ({ ...t, ...Object.fromEntries(ev.segments.map((x: { i: number; text: string }) => [x.i, x.text])) }))
          if (ev.done) complete = !!ev.complete
        },
        ctl.signal,
      )
      setTransDone(complete)
      if (!complete) notify('部分字幕没有翻译成功，未翻译的显示原文；再点「继续翻译」补齐', true)
    } catch (e: any) {
      if (e.name !== 'AbortError') notify(e.status === 412 ? '还没有配置 AI 模型' : `翻译失败：${e.message}`, true)
    } finally {
      setTransBusy(false)
    }
  }

  /** Subtitle text as currently displayed (original / translated / both). */
  const segText = (s: VideoSubtitleSeg, i: number) => {
    const t = trans[i]
    if (!t || !subView) return s.text
    return subView === 'translated' ? t : `${s.text}\n${t}`
  }

  const videoTrack = useMemo<VideoTrack | null>(() => {
    if (!article) return null
    const raw = article.video_id || ''
    const idx = raw.indexOf(':')
    if (idx <= 0) return null
    const platform = raw.slice(0, idx)
    const videoId = raw.slice(idx + 1)
    if ((platform !== 'youtube' && platform !== 'bilibili') || !videoId) return null
    return {
      articleId: article.id,
      platform: platform as VideoPlatform,
      videoId,
      title: articleTitle(article),
      feedTitle: article.feed_title,
      articleUrl: article.url,
      image: article.image,
    }
  }, [article])

  // Attach this video to the global persistent video player (unless another video is actively floating).
  useEffect(() => {
    if (!videoTrack) return
    videoPlayer.attachInline(videoTrack)
  }, [videoTrack, videoPlayer.attachInline])

  // Register inline video slot geometry so the single persistent iframe docks over it seamlessly.
  useEffect(() => {
    if (!article || !videoTrack || !slotRef.current) return
    const slotEl = slotRef.current
    videoPlayer.registerSlot({
      articleId: article.id,
      slotEl,
      scrollEl: scrollRef.current,
    })
    return () => {
      videoPlayer.unregisterSlot(article.id, slotEl)
    }
  }, [article?.id, videoTrack?.videoId, videoPlayer.registerSlot, videoPlayer.unregisterSlot])

  const isCurrent = Boolean(article && videoPlayer.track?.articleId === article.id)
  const isInlineActive = isCurrent && videoPlayer.mode === 'inline'

  // 转写学习 entries without an embeddable platform player (§3.8): audio plays in the global
  // audio engine (keeps playing across pages); a 收藏 video file plays in a native <video>.
  const mediaKey = article?.video_id || ''
  const nativeVideo = Boolean(article?.audio && article.media_kind === 'video' && mediaKey.startsWith('collect:'))
  const audioEntry = Boolean(article?.audio && !videoTrack && !nativeVideo)
  // Generic sites through yt-dlp (§7.3.1): Vimeo / TED embeds, otherwise cover + link.
  const webEntry = mediaKey.startsWith('web:')

  const seekTo = (sec: number) => {
    if (videoTrack) {
      videoPlayer.seekTo(sec, videoTrack)
      return
    }
    if (webEntry) {
      const msg = webPlayerRef.current?.seek(sec)
      if (msg) notify(msg)
      return
    }
    if (nativeVideo && nativeVideoRef.current) {
      nativeVideoRef.current.currentTime = sec
      void nativeVideoRef.current.play().catch(() => {})
      return
    }
    if (audioEntry && article) {
      if (audioPlayer.track?.articleId === article.id) {
        audioPlayer.seek(sec)
        if (audioPlayer.status !== 'playing') audioPlayer.toggle()
      } else {
        audioPlayer.playTrack(
          {
            articleId: article.id,
            audioUrl: article.audio!,
            title: articleTitle(article),
            feedTitle: article.feed_title,
            feedId: article.feed_id,
            author: article.author,
            image: article.image,
            articleUrl: article.url,
          },
          { startAt: sec },
        )
      }
    }
  }

  const transcribe = async () => {
    setTranscribing(true)
    try {
      const r = await videoApi.transcribe(id)
      setSubStatus(r.status)
      setSubLang(r.lang || '')
      setSubErr('')
      setSegments(r.segments || [])
      setTab('subtitles')
      notify(`转写完成：${r.segments.length} 段`)
    } catch (e: any) {
      notify(e.message || '转写失败', true)
    } finally {
      setTranscribing(false)
    }
  }

  const openMini = () => {
    if (!videoTrack) return
    if (isCurrent) videoPlayer.toMini(true)
    else videoPlayer.playVideo(videoTrack, 'mini')
  }

  const openExpanded = () => {
    if (!videoTrack) return
    if (isCurrent) videoPlayer.toExpanded()
    else videoPlayer.playVideo(videoTrack, 'expanded')
  }

  const genSummary = async (force = false) => {
    setSumLoading(true)
    try {
      const s = await videoApi.summary(id, force)
      setSummary(s)
    } catch (e: unknown) {
      notify(e instanceof Error ? e.message : '生成摘要失败', true)
    } finally {
      setSumLoading(false)
    }
  }

  const filteredSegments = useMemo(() => {
    const q = subQuery.trim().toLowerCase()
    const all = segments.map((s, i) => ({ ...s, i }))
    if (!q) return all
    return all.filter((s) => s.text.toLowerCase().includes(q) || (trans[s.i] || '').toLowerCase().includes(q))
  }, [segments, subQuery, trans])

  if (!article) {
    return (
      <div className="flex flex-1 flex-col gap-4 p-6">
        <div className="ui-skeleton mx-auto aspect-video w-full max-w-3xl rounded-xl" />
        <div className="ui-skeleton mx-auto h-32 w-full max-w-3xl rounded-xl" />
      </div>
    )
  }

  return (
    <div className="flex h-full min-h-0">
      <div className="flex min-w-0 flex-1 flex-col overflow-hidden bg-page">
        {/* Toolbar */}
        <div className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-hairline bg-canvas px-4">
          <div className="flex min-w-0 items-center gap-2">
            <button type="button" onClick={onBack} className="ui-icon-btn xl:hidden" aria-label="返回">
              <ArrowLeft className="h-4 w-4" />
            </button>
            <Video className="h-4 w-4 shrink-0 text-primary" />
            <h2 className="truncate text-[14px] font-semibold text-ink">{articleTitle(article)}</h2>
          </div>
          <div className="flex shrink-0 items-center gap-1">
            {videoTrack && (
              <>
                <button
                  type="button"
                  className={`ui-icon-btn ${isCurrent && (videoPlayer.mode === 'mini' || videoPlayer.mode === 'collapsed') ? 'bg-primary-soft text-primary-ink' : ''}`}
                  aria-label="小屏播放"
                  title="悬浮小屏播放（切换其他页面不中断）"
                  onClick={openMini}
                >
                  <PictureInPicture2 className="h-4 w-4" />
                </button>
                <button
                  type="button"
                  className={`ui-icon-btn ${isCurrent && videoPlayer.mode === 'expanded' ? 'bg-primary-soft text-primary-ink' : ''}`}
                  aria-label="放大播放"
                  title="放大播放"
                  onClick={openExpanded}
                >
                  <Maximize2 className="h-4 w-4" />
                </button>
              </>
            )}
            <button
              type="button"
              className={`ui-icon-btn ${isLater(article.id) ? 'bg-primary-soft text-primary-ink' : ''}`}
              aria-label={isLater(article.id) ? '移出稍后查看' : '加入稍后播放'}
              title={isLater(article.id) ? '已在稍后查看（点击移出）' : '加入稍后播放（多端同步）'}
              onClick={() => void toggleLater(article.id, '稍后播放')}
            >
              {isLater(article.id) ? <BookmarkCheck className="h-4 w-4" /> : <Bookmark className="h-4 w-4" />}
            </button>
            {enabled('collect') ? (
              <CollectButton rssArticleId={article.id} className="ui-icon-btn" />
            ) : (
            <button
              type="button"
              className={`ui-icon-btn ${article.starred ? 'text-tone-warn' : ''}`}
              aria-label={article.starred ? '取消收藏' : '收藏'}
              title={article.starred ? '取消收藏' : '收藏'}
              onClick={() => {
                const next = !article.starred
                setArticle({ ...article, starred: next })
                onState(article.id, { starred: next })
                rssApi.setState(article.id, { starred: next }).catch(() => {})
              }}
            >
              <Star className="h-4 w-4" fill={article.starred ? 'currentColor' : 'none'} />
            </button>
            )}
            {enabled('notes') && (
              <button
                type="button"
                className="ui-icon-btn"
                disabled={savingNote}
                aria-label="存为笔记"
                title="存为笔记（含带时间戳章节）"
                onClick={async () => {
                  setSavingNote(true)
                  try {
                    const n = await rssApi.toNote(article.id, 'original')
                    notify(`已存为笔记「${n.title}」`, { link: { module: 'notes', tab: n.id }, actionLabel: '打开笔记' })
                  } catch (e: any) {
                    notify('存为笔记失败：' + e.message, true)
                  } finally {
                    setSavingNote(false)
                  }
                }}
              >
                {savingNote ? <Loader2 className="h-4 w-4 animate-spin" /> : <NotebookPen className="h-4 w-4" />}
              </button>
            )}
            {enabled('practice') && (
              <button type="button" className="ui-icon-btn" aria-label="生成知识卡片" title="要点生成知识卡片" onClick={() => setCardsOpen(true)}>
                <Layers className="h-4 w-4" />
              </button>
            )}
            <button type="button" className="ui-icon-btn" aria-label="AI 伴读" title="AI 伴读" onClick={onCompanion}>
              <Sparkles className="h-4 w-4" />
            </button>
            {article.url && (
              <a href={article.url} target="_blank" rel="noreferrer" className="ui-icon-btn" aria-label="在原站打开" title="在原站打开">
                <ExternalLink className="h-4 w-4" />
              </a>
            )}
          </div>
        </div>

        {/* Video Player + Tabs Body */}
        <div ref={scrollRef} className="flex-1 space-y-5 overflow-y-auto p-5">
          {audioEntry && (
            <div className="mx-auto w-full max-w-3xl">
              <EpisodePlayerCard article={article} />
            </div>
          )}
          {webEntry && <WebMediaPlayer article={article} ref={webPlayerRef} />}
          {nativeVideo && (
            <video
              ref={nativeVideoRef}
              src={article.audio}
              controls
              preload="metadata"
              className="mx-auto aspect-video w-full max-w-3xl rounded-xl border border-hairline bg-black shadow-sm"
            />
          )}
          {videoTrack && (
            <div
              ref={slotRef}
              className="relative mx-auto aspect-video w-full max-w-3xl overflow-hidden rounded-xl border border-hairline bg-black shadow-sm"
            >
              {isInlineActive ? (
                <div className="flex h-full w-full items-center justify-center text-[12px] text-white/50">正在加载播放器…</div>
              ) : isCurrent ? (
                <div className="relative flex h-full w-full flex-col items-center justify-center gap-3 overflow-hidden bg-surface p-6 text-center">
                  {article.image && (
                    <img
                      src={article.image}
                      alt=""
                      referrerPolicy="no-referrer"
                      className="pointer-events-none absolute inset-0 h-full w-full scale-105 object-cover opacity-20 blur-md"
                    />
                  )}
                  <div className="relative z-10 flex flex-col items-center gap-3">
                    <div className="flex h-11 w-11 items-center justify-center rounded-full bg-primary-soft text-primary">
                      <PictureInPicture2 className="h-5 w-5" />
                    </div>
                    <div className="space-y-1">
                      <div className="text-[14px] font-medium text-ink">
                        {videoPlayer.mode === 'expanded'
                          ? '当前正在放大弹窗播放'
                          : videoPlayer.mode === 'collapsed'
                            ? '当前已收起至右下角胶囊播放'
                            : '当前正在悬浮小屏播放'}
                      </div>
                      <div className="text-[12px] text-muted">切换至其他页面也会保持连续播放，不中断进度</div>
                    </div>
                    <div className="flex flex-wrap items-center justify-center gap-2">
                      <button type="button" onClick={videoPlayer.toInline} className="ui-btn ui-btn-primary ui-btn-sm">
                        <ArrowDownToLine className="h-3.5 w-3.5" /> 恢复到此处播放
                      </button>
                      {videoPlayer.mode !== 'expanded' && (
                        <button type="button" onClick={videoPlayer.toExpanded} className="ui-btn ui-btn-sm">
                          <Maximize2 className="h-3.5 w-3.5" /> 放大播放
                        </button>
                      )}
                    </div>
                  </div>
                </div>
              ) : (
                <div className="relative flex h-full w-full flex-col items-center justify-center gap-3 overflow-hidden bg-black/90 p-6 text-center text-white">
                  {article.image && (
                    <img
                      src={article.image}
                      alt=""
                      referrerPolicy="no-referrer"
                      className="pointer-events-none absolute inset-0 h-full w-full object-cover opacity-35"
                    />
                  )}
                  <div className="relative z-10 flex flex-col items-center gap-3">
                    <div className="flex flex-wrap items-center justify-center gap-2">
                      <button
                        type="button"
                        onClick={() => videoPlayer.playVideo(videoTrack, 'inline')}
                        className="ui-btn ui-btn-primary"
                      >
                        <Play className="h-4 w-4" /> 在此播放
                      </button>
                      <button
                        type="button"
                        onClick={() => videoPlayer.playVideo(videoTrack, 'mini')}
                        className="ui-btn bg-black/60 text-white hover:bg-black/80"
                      >
                        <PictureInPicture2 className="h-4 w-4" /> 小屏播放
                      </button>
                    </div>
                    {videoPlayer.track && (
                      <div className="max-w-md truncate rounded-full bg-black/60 px-3 py-1 text-[11.5px] text-white/80">
                        悬浮窗正在播放：{videoPlayer.track.title}
                      </div>
                    )}
                  </div>
                </div>
              )}
            </div>
          )}

          {/* Subtitle status + Tabs */}
          <div className="mx-auto max-w-3xl space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <Segmented
                value={tab}
                onChange={setTab}
                options={[
                  { value: 'summary', label: 'AI 摘要' },
                  { value: 'chapters', label: '章节', count: summary?.chapters?.length || 0 },
                  { value: 'subtitles', label: '字幕', count: segments.length },
                ]}
              />
              <div className="flex items-center gap-2">
                <Pill tone={subStatus === 'ok' ? 'ok' : subStatus === 'error' ? 'error' : 'neutral'} dot>
                  {subStatus === 'loading'
                    ? '获取字幕中…'
                    : subStatus === 'ok'
                      ? `字幕就绪 (${subLang || 'auto'})`
                      : subStatus === 'none'
                        ? '无字幕'
                        : '字幕获取失败'}
                </Pill>
                <button
                  type="button"
                  aria-label="重新拉取字幕"
                  title="重新拉取字幕"
                  onClick={() => {
                    setSubStatus('loading')
                    videoApi
                      .subtitles(id, true)
                      .then((r) => {
                        setSubStatus(r.status)
                        setSubLang(r.lang || '')
                        setSubErr(r.error || '')
                        setSegments(r.segments || [])
                      })
                      .catch(() => setSubStatus('error'))
                  }}
                  className="ui-icon-btn h-7 w-7"
                >
                  <RefreshCw className="h-3.5 w-3.5" />
                </button>
                {(subStatus !== 'ok' || !videoTrack) && subStatus !== 'loading' && (
                  <button
                    type="button"
                    className="ui-btn ui-btn-sm"
                    disabled={transcribing}
                    title="用语音转写生成带时间轴的文字稿（需在 AI 设置里配置语音转写接口）"
                    onClick={() => void transcribe()}
                  >
                    {transcribing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Mic className="h-3.5 w-3.5" />}
                    {transcribing ? '转写中…' : subStatus === 'ok' ? '重新转写' : '语音转写'}
                  </button>
                )}
              </div>
            </div>

            {subErr && (
              <Notice tone="warn" icon={AlertTriangle}>
                {subErr}
              </Notice>
            )}

            {tab === 'summary' && (
              <div className="space-y-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-[13px] text-muted">基于真实字幕生成带时间戳章节、核心要点与术语表</span>
                  <button
                    type="button"
                    disabled={sumLoading || subStatus !== 'ok'}
                    onClick={() => genSummary(Boolean(summary))}
                    className="ui-btn ui-btn-primary ui-btn-sm"
                  >
                    {sumLoading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Sparkles className="h-3.5 w-3.5" />}
                    {summary ? '重新生成' : '生成 AI 视频摘要'}
                  </button>
                </div>
                {summary ? (
                  <div className="space-y-4">
                    <Card title={summary.one_liner}>
                      <div className="space-y-1.5 text-[13px] text-muted">
                        {summary.audience && <div>适合谁看：{summary.audience}</div>}
                        {summary.worth_watching && <div>观看建议：{summary.worth_watching}</div>}
                      </div>
                    </Card>
                    {summary.key_points?.length > 0 && (
                      <Card title="关键要点">
                        <ul className="list-disc space-y-1.5 pl-4 text-[13px] leading-relaxed text-body">
                          {summary.key_points.map((kp, i) => (
                            <li key={i}>{kp}</li>
                          ))}
                        </ul>
                      </Card>
                    )}
                    {summary.glossary?.length > 0 && (
                      <Card title="术语表">
                        <div className="space-y-2 text-[13px] leading-relaxed text-body">
                          {summary.glossary.map((g, i) => (
                            <div key={i}>
                              <strong className="text-ink">{g.term}</strong>：{g.explain}
                            </div>
                          ))}
                        </div>
                      </Card>
                    )}
                  </div>
                ) : (
                  <EmptyState icon={Sparkles} title="尚未生成视频摘要" description="等待字幕就绪后，点击上方「生成 AI 视频摘要」提炼章节与要点。" />
                )}
              </div>
            )}

            {tab === 'chapters' && (
              <div className="space-y-3">
                {!summary?.chapters?.length ? (
                  <EmptyState icon={Video} title="暂无带时间戳章节" description="请先在「AI 摘要」中生成视频摘要，即可点击时间戳跳转对应位置。" />
                ) : (
                  <Card flush>
                    <div className="divide-y divide-hairline-soft">
                      {summary.chapters.map((ch, i) => (
                        <div key={i} className="space-y-1.5 px-5 py-3.5 text-[13px]">
                          <button
                            type="button"
                            onClick={() => seekTo(ch.time_s)}
                            className="flex items-center gap-2 text-left font-medium text-ink hover:text-primary"
                          >
                            <span className="inline-flex items-center gap-1 rounded bg-primary-soft px-1.5 py-0.5 font-mono text-[11px] tabular-nums text-primary-ink">
                              <Play className="h-3 w-3" /> {ch.time_str}
                            </span>
                            <span>{ch.title}</span>
                          </button>
                          <ul className="list-disc space-y-0.5 pl-5 text-body">
                            {(ch.points || []).map((p, j) => (
                              <li key={j}>{p}</li>
                            ))}
                          </ul>
                        </div>
                      ))}
                    </div>
                  </Card>
                )}
              </div>
            )}

            {tab === 'subtitles' && (
              <div className="space-y-3">
                <div className="flex flex-wrap items-center gap-2">
                  <SearchField value={subQuery} onChange={setSubQuery} placeholder="搜索字幕（原文与译文）…" className="min-w-0 flex-1" />
                  {segments.length > 0 && (
                    <>
                      <Segmented
                        value={subView || 'original'}
                        onChange={(v) => setSubView(v === 'original' ? '' : (v as 'translated' | 'bilingual'))}
                        options={[
                          { value: 'original', label: '原文' },
                          { value: 'translated', label: '译文' },
                          { value: 'bilingual', label: '双语' },
                        ]}
                      />
                      {transBusy ? (
                        <button type="button" className="ui-btn h-8" onClick={() => transAbort.current?.abort()}>
                          <Loader2 className="h-3.5 w-3.5 animate-spin" /> 翻译中 {Object.keys(trans).length}/{segments.length}
                        </button>
                      ) : transDone ? (
                        <button type="button" className="ui-btn h-8" title="重新翻译全部字幕" onClick={() => void translate(true)}>
                          <RefreshCw className="h-3.5 w-3.5" /> 重新翻译
                        </button>
                      ) : (
                        <button type="button" className="ui-btn h-8" title={`用 AI 把字幕翻译成${subTarget === 'zh-CN' ? '简体中文' : subTarget}（结果缓存在本机）`} onClick={() => void translate()}>
                          <Languages className="h-3.5 w-3.5" /> {Object.keys(trans).length ? '继续翻译' : '翻译字幕'}
                        </button>
                      )}
                    </>
                  )}
                </div>
                <Card flush>
                  <div className="max-h-[420px] divide-y divide-hairline-soft overflow-y-auto text-[13px]">
                    {filteredSegments.map((s) => (
                      <div key={s.i} className="ui-row-hover group flex items-start gap-3 px-4 py-2.5">
                        <button
                          type="button"
                          onClick={() => seekTo(s.start)}
                          className="shrink-0 pt-0.5 font-mono text-[12px] tabular-nums text-primary hover:underline"
                        >
                          {fmtSec(s.start)}
                        </button>
                        <span className="flex-1 leading-relaxed text-body">
                          {subView === 'translated' && trans[s.i] ? (
                            trans[s.i]
                          ) : (
                            <>
                              {s.text}
                              {subView === 'bilingual' && trans[s.i] && <span className="mt-0.5 block text-muted">{trans[s.i]}</span>}
                            </>
                          )}
                        </span>
                        {enabled('notes') && (
                          <button
                            type="button"
                            onClick={() =>
                              onQuote(
                                quoteMarkdown(`[${fmtSec(s.start)}] ${segText(s, s.i)}`, {
                                  title: articleTitle(article),
                                  url: article.url,
                                  feed_title: article.feed_title,
                                }),
                                articleTitle(article),
                              )
                            }
                            className="shrink-0 text-[12px] text-primary opacity-100 hover:underline sm:opacity-0 sm:group-hover:opacity-100"
                          >
                            引用
                          </button>
                        )}
                        {enabled('collect') && (
                          <button
                            type="button"
                            onClick={() =>
                              collectApi.fromRSSExcerpt(article.id, { content: `[${fmtSec(s.start)}] ${segText(s, s.i)}` }).then(
                                (r) => notify('已添加到收藏', { onClick: () => openCollectItem(r.item.id), actionLabel: '加标签/备注' }),
                                (e) => notify(`收藏失败：${e.message}`, true),
                              )
                            }
                            className="shrink-0 text-[12px] text-primary opacity-100 hover:underline sm:opacity-0 sm:group-hover:opacity-100"
                          >
                            收藏
                          </button>
                        )}
                      </div>
                    ))}
                    {filteredSegments.length === 0 && <div className="py-10 text-center text-[13px] text-muted">无匹配字幕</div>}
                  </div>
                </Card>
              </div>
            )}
          </div>
        </div>
      </div>
      {aside}

      <GenerateCardsModal
        open={cardsOpen}
        onClose={() => setCardsOpen(false)}
        title={articleTitle(article)}
        text={
          summary
            ? [summary.one_liner, ...(summary.key_points || []), ...(summary.glossary || []).map((g) => `${g.term}: ${g.explain}`)].join('\n')
            : segments
                .slice(0, 60)
                .map((s, i) => segText(s, i))
                .join('\n')
        }
        sourceKind="video"
        sourceId={article.id}
        sourceUrl={article.url}
      />
    </div>
  )
}

export type StudyDialogTab = 'search' | 'podcast' | 'paste'

export function PasteVideoDialog({
  folders = [],
  initialTab = 'search',
  onClose,
  onAdded,
  onSubscribed,
}: {
  folders?: string[]
  initialTab?: StudyDialogTab
  onClose: () => void
  onAdded: (articleId: string) => void
  onSubscribed?: (feed: Feed) => void
}) {
  const [tab, setTab] = useState<StudyDialogTab>(initialTab)
  const [url, setUrl] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  const submit = async () => {
    if (!url.trim()) return
    setBusy(true)
    setErr('')
    try {
      // 转写学习 entry: YouTube / B 站 videos and direct audio links (.mp3 / .m4a …).
      const r = await videoApi.study({ url: url.trim() })
      onAdded(r.article.id)
      onClose()
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : '解析视频失败')
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog
      title="视频与转写学习"
      wide
      onClose={onClose}
      footer={
        tab === 'paste' ? (
          <>
            <button type="button" onClick={onClose} className="ui-btn">
              取消
            </button>
            <button type="button" disabled={busy || !url.trim()} onClick={submit} className="ui-btn ui-btn-primary">
              {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              {busy ? '解析中…' : '添加并打开'}
            </button>
          </>
        ) : (
          <button type="button" onClick={onClose} className="ui-btn">
            完成
          </button>
        )
      }
    >
      <div className="no-scrollbar -mt-2 flex gap-1 overflow-x-auto border-b border-hairline" role="tablist">
        {(
          [
            ['search', '搜索视频 / 频道'],
            ['podcast', '播客单集'],
            ['paste', '粘贴链接'],
          ] as const
        ).map(([id, label]) => (
          <button
            key={id}
            type="button"
            role="tab"
            aria-selected={tab === id}
            onClick={() => setTab(id)}
            className={`-mb-px shrink-0 whitespace-nowrap border-b-2 px-3 py-2 text-[13px] ${tab === id ? 'border-primary font-medium text-ink' : 'border-transparent text-muted hover:text-ink'}`}
          >
            {label}
          </button>
        ))}
      </div>

      {tab === 'search' ? (
        <VideoSearchPanel
          folders={folders}
          defaultType="video"
          onSubscribed={onSubscribed}
          onVideoAdded={(aid) => {
            onAdded(aid)
            onClose()
          }}
        />
      ) : tab === 'podcast' ? (
        <PodcastPicker
          onAdded={(aid) => {
            onAdded(aid)
            onClose()
          }}
        />
      ) : (
        <div className="space-y-3">
          <p className="text-[12px] leading-relaxed text-muted">
            支持 YouTube（watch / youtu.be / shorts）、B 站（BV 链接、b23.tv 短链）与音频直链（.mp3 / .m4a 等，可语音转写），无需先订阅即可学习并生成 AI 摘要。其他站点（TED、Vimeo、抖音、X 等）交给本机的 yt-dlp 识别：有字幕就取字幕，没有可以语音转写。B 站需要登录才能看的字幕，可以在浏览器扩展里把页面字幕送过来。
          </p>
          <Field label="链接">
            <input
              autoFocus
              value={url}
              onChange={(e) => setUrl(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && submit()}
              placeholder="视频或音频链接：YouTube、B 站、音频直链，或 yt-dlp 支持的其他站点"
              className="ui-input font-mono"
            />
          </Field>
          {err && (
            <Notice tone="error" icon={AlertTriangle}>
              {err}
            </Notice>
          )}
        </div>
      )}
    </Dialog>
  )
}

export function YtDlpSettingsSection() {
  const { notify } = useShell()
  const [localPath, setLocalPath] = useState('')
  const [resolved, setResolved] = useState('')
  const [version, setVersion] = useState('')
  const [err, setErr] = useState('')
  const [updating, setUpdating] = useState(false)
  const [updateOut, setUpdateOut] = useState('')

  useEffect(() => {
    videoApi
      .ytdlpStatus()
      .then((r) => {
        setLocalPath(r.local_path || '')
        setResolved(r.resolved || '')
        setVersion(r.version || '')
        setErr(r.error || '')
      })
      .catch(() => {})
  }, [])

  const save = async () => {
    const r = await videoApi.saveLocalSettings(localPath)
    setResolved(r.resolved || '')
    setVersion(r.version || '')
    setErr(r.error || '')
    notify('已保存 yt-dlp 路径')
  }

  return (
    <div className="mt-4 space-y-2.5 border-t border-hairline pt-4">
      <Field
        label="视频字幕 · yt-dlp 路径（仅本机，不同步）"
        hint={resolved ? `当前生效：${resolved}${version ? ` (v${version})` : ''}` : err || '未检测到 yt-dlp，留空自动从 PATH 查找'}
      >
        <div className="flex flex-wrap gap-2">
          <input
            value={localPath}
            onChange={(e) => setLocalPath(e.target.value)}
            placeholder="留空自动从 PATH 查找 yt-dlp"
            className="ui-input ui-input-sm min-w-[160px] flex-1 font-mono"
          />
          <button type="button" onClick={save} className="ui-btn ui-btn-sm">
            保存路径
          </button>
          <button
            type="button"
            disabled={updating || !resolved}
            onClick={async () => {
              setUpdating(true)
              try {
                const r = await videoApi.ytdlpUpdate()
                setUpdateOut(r.output || (r.ok ? '已是最新' : '更新失败'))
              } finally {
                setUpdating(false)
              }
            }}
            className="ui-btn ui-btn-sm"
          >
            {updating ? '检查中…' : '检查更新'}
          </button>
        </div>
      </Field>
      {updateOut && <div className="whitespace-pre-wrap font-mono text-[11px] text-muted">{updateOut}</div>}
    </div>
  )
}
