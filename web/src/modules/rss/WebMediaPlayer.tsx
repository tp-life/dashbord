import { useImperativeHandle, useRef, type Ref } from 'react'
import { ExternalLink, Globe } from 'lucide-react'
import type { ArticleDetail } from './api'

// Player for generic-site study entries (platform=web, docs/plans/clipper.md §7.3.1).
// Vimeo and TED have stable official embeds; every other site shows the cover and a link to the
// original page, and transcript timestamps open the page with ?t=.

export interface WebMediaHandle {
  /** Seeks to sec; returns a message when the player cannot. */
  seek: (sec: number) => string | null
}

type Embed = { kind: 'vimeo'; src: string } | { kind: 'ted'; src: string } | { kind: 'link' }

function clock(sec: number) {
  const s = Math.max(0, Math.floor(sec))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const p = (n: number) => String(n).padStart(2, '0')
  return (h ? `${h}:${p(m)}` : p(m)) + ':' + p(s % 60)
}

/** "web:<extractor>:<id>" → extractor and ID. */
export function webMediaKey(videoId?: string): { extractor: string; id: string } | null {
  if (!videoId?.startsWith('web:')) return null
  const rest = videoId.slice(4)
  const i = rest.indexOf(':')
  if (i <= 0) return null
  return { extractor: rest.slice(0, i), id: rest.slice(i + 1) }
}

function embedOf(article: ArticleDetail): Embed {
  const key = webMediaKey(article.video_id)
  if (key?.extractor === 'vimeo' && /^\d+$/.test(key.id)) return { kind: 'vimeo', src: `https://player.vimeo.com/video/${key.id}?dnt=1` }
  if (key && key.extractor.startsWith('ted')) {
    try {
      const u = new URL(article.url)
      const slug = u.pathname.split('/').filter(Boolean).pop() || ''
      if (u.pathname.includes('/talks/') && /^[\w-]+$/.test(slug)) return { kind: 'ted', src: `https://embed.ted.com/talks/${slug}` }
    } catch {
      /* not a TED page URL: link */
    }
  }
  return { kind: 'link' }
}

/** The page URL with ?t=<sec> (understood by many sites; harmless elsewhere). */
function pageAt(url: string, sec: number) {
  try {
    const u = new URL(url)
    u.searchParams.set('t', String(Math.floor(sec)))
    return u.toString()
  } catch {
    return url
  }
}

export function WebMediaPlayer({ article, ref }: { article: ArticleDetail; ref?: Ref<WebMediaHandle> }) {
  const frame = useRef<HTMLIFrameElement | null>(null)
  const embed = embedOf(article)

  useImperativeHandle(
    ref,
    () => ({
      seek: (sec: number) => {
        if (embed.kind === 'vimeo') {
          const w = frame.current?.contentWindow
          if (!w) return '播放器还没加载好'
          w.postMessage(JSON.stringify({ method: 'setCurrentTime', value: sec }), 'https://player.vimeo.com')
          w.postMessage(JSON.stringify({ method: 'play' }), 'https://player.vimeo.com')
          return null
        }
        if (embed.kind === 'ted') return `TED 播放器不支持跳转，请在播放器里拖到 ${clock(sec)}`
        window.open(pageAt(article.url, sec), '_blank', 'noopener,noreferrer')
        return null
      },
    }),
    [embed.kind, article.url],
  )

  if (embed.kind !== 'link') {
    return (
      <div className="relative mx-auto aspect-video w-full max-w-3xl overflow-hidden rounded-xl border border-hairline bg-black shadow-sm">
        <iframe
          ref={frame}
          src={embed.src}
          title={article.title}
          className="h-full w-full"
          allow="autoplay; fullscreen; picture-in-picture; encrypted-media"
          allowFullScreen
          referrerPolicy="strict-origin-when-cross-origin"
        />
      </div>
    )
  }
  let host = ''
  try {
    host = new URL(article.url).hostname.replace(/^www\./, '')
  } catch {
    /* shown without host */
  }
  return (
    <div className="relative mx-auto flex aspect-video w-full max-w-3xl flex-col items-center justify-center gap-3 overflow-hidden rounded-xl border border-hairline bg-black/90 p-6 text-center text-white shadow-sm">
      {article.image && (
        <img src={article.image} alt="" referrerPolicy="no-referrer" className="pointer-events-none absolute inset-0 h-full w-full object-cover opacity-35" />
      )}
      <div className="relative z-10 flex flex-col items-center gap-3">
        <div className="flex h-11 w-11 items-center justify-center rounded-full bg-white/15">
          <Globe className="h-5 w-5" />
        </div>
        <div className="space-y-1">
          <div className="text-[14px] font-medium">{host ? `${host} 的视频不能在这里播放` : '这个视频不能在这里播放'}</div>
          <div className="text-[12px] text-white/70">在原站观看；点文稿里的时间会在原站打开对应位置（部分站点不支持定位）</div>
        </div>
        <a href={article.url} target="_blank" rel="noopener noreferrer" className="ui-btn ui-btn-primary">
          <ExternalLink className="h-4 w-4" /> 在原站打开
        </a>
      </div>
    </div>
  )
}
