import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { AlertTriangle, ArrowLeft, ExternalLink, Layers, Loader2, NotebookPen, Play, RefreshCw, Sparkles, Star, Video } from 'lucide-react'
import { useShell } from '../../shell/context'
import { useFeatures } from '../../shell/features'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { Dialog, Field } from '../../ui/forms'
import { Card, EmptyState, Notice, Pill, SearchField, Segmented } from '../../ui/kit'
import { articleTitle, quoteMarkdown, rssApi, videoApi, type ArticleDetail, type VideoSubtitleSeg, type VideoSummary } from './api'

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
  const [article, setArticle] = useState<ArticleDetail | null>(null)
  const [tab, setTab] = useState<'summary' | 'chapters' | 'subtitles'>('summary')
  const [seekSec, setSeekSec] = useState(0)
  const [subStatus, setSubStatus] = useState<'loading' | 'ok' | 'none' | 'error'>('loading')
  const [subErr, setSubErr] = useState('')
  const [subLang, setSubLang] = useState('')
  const [segments, setSegments] = useState<VideoSubtitleSeg[]>([])
  const [subQuery, setSubQuery] = useState('')
  const [summary, setSummary] = useState<VideoSummary | null>(null)
  const [sumLoading, setSumLoading] = useState(false)
  const [savingNote, setSavingNote] = useState(false)
  const [cardsOpen, setCardsOpen] = useState(false)
  const iframeRef = useRef<HTMLIFrameElement | null>(null)

  useEffect(() => {
    setArticle(null)
    setSummary(null)
    setSeekSec(0)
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

  const [platform, vid] = useMemo(() => {
    const raw = article?.video_id || ''
    const idx = raw.indexOf(':')
    return idx > 0 ? [raw.slice(0, idx), raw.slice(idx + 1)] : ['', '']
  }, [article?.video_id])

  const seekTo = (sec: number) => {
    setSeekSec(sec)
    if (platform === 'youtube' && iframeRef.current?.contentWindow) {
      iframeRef.current.contentWindow.postMessage(JSON.stringify({ event: 'command', func: 'seekTo', args: [sec, true] }), '*')
    }
  }

  const embedUrl = useMemo(() => {
    if (platform === 'youtube' && vid) {
      return `https://www.youtube-nocookie.com/embed/${encodeURIComponent(vid)}?enablejsapi=1&rel=0&start=${Math.floor(seekSec)}`
    }
    if (platform === 'bilibili' && vid) {
      return `https://player.bilibili.com/player.html?bvid=${encodeURIComponent(vid)}&high_quality=1&danmaku=0&t=${Math.floor(seekSec)}`
    }
    return ''
  }, [platform, vid, seekSec])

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
    if (!q) return segments
    return segments.filter((s) => s.text.toLowerCase().includes(q))
  }, [segments, subQuery])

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
        <div className="flex-1 space-y-5 overflow-y-auto p-5">
          {embedUrl && (
            <div className="mx-auto aspect-video w-full max-w-3xl overflow-hidden rounded-xl border border-hairline bg-black shadow-sm">
              <iframe
                ref={iframeRef}
                key={platform === 'bilibili' ? embedUrl : `${platform}:${vid}`}
                src={embedUrl}
                className="h-full w-full border-0"
                allow="accelerometer; autoplay; clipboard-write; encrypted-media; gyroscope; picture-in-picture"
                allowFullScreen
              />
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
                <SearchField value={subQuery} onChange={setSubQuery} placeholder="搜索字幕内容…" className="w-full" />
                <Card flush>
                  <div className="max-h-[420px] divide-y divide-hairline-soft overflow-y-auto text-[13px]">
                    {filteredSegments.map((s, i) => (
                      <div key={i} className="ui-row-hover group flex items-start gap-3 px-4 py-2.5">
                        <button
                          type="button"
                          onClick={() => seekTo(s.start)}
                          className="shrink-0 pt-0.5 font-mono text-[12px] tabular-nums text-primary hover:underline"
                        >
                          {fmtSec(s.start)}
                        </button>
                        <span className="flex-1 leading-relaxed text-body">{s.text}</span>
                        {enabled('notes') && (
                          <button
                            type="button"
                            onClick={() =>
                              onQuote(
                                quoteMarkdown(`[${fmtSec(s.start)}] ${s.text}`, {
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
                .map((s) => s.text)
                .join('\n')
        }
        sourceKind="video"
        sourceId={article.id}
        sourceUrl={article.url}
      />
    </div>
  )
}

export function PasteVideoDialog({ onClose, onAdded }: { onClose: () => void; onAdded: (articleId: string) => void }) {
  const [url, setUrl] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')

  const submit = async () => {
    if (!url.trim()) return
    setBusy(true)
    setErr('')
    try {
      const r = await videoApi.paste(url.trim())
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
      title="粘贴单个视频链接"
      description="支持 YouTube（watch / youtu.be / shorts）与 Bilibili（BV 号 / b23.tv 短链），无需先订阅频道。"
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" disabled={busy || !url.trim()} onClick={submit} className="ui-btn ui-btn-primary">
            {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {busy ? '解析中…' : '添加并打开'}
          </button>
        </>
      }
    >
      <Field label="视频链接">
        <input
          autoFocus
          value={url}
          onChange={(e) => setUrl(e.target.value)}
          onKeyDown={(e) => e.key === 'Enter' && submit()}
          placeholder="https://www.youtube.com/watch?v=... 或 https://www.bilibili.com/video/BV..."
          className="ui-input font-mono"
        />
      </Field>
      {err && (
        <Notice tone="error" icon={AlertTriangle}>
          {err}
        </Notice>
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
