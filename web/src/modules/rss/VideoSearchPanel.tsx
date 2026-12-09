import { useCallback, useState } from 'react'
import { AlertTriangle, Check, ExternalLink, Loader2, Play, Plus, Search, Tv, UserPlus, Video } from 'lucide-react'
import { useShell } from '../../shell/context'
import { EmptyState, Notice, Segmented } from '../../ui/kit'
import { feedTitle, rssApi, videoApi, type Feed, type VideoSearchItem } from './api'

type SearchPlatform = 'all' | 'youtube' | 'bilibili'
type SearchType = 'video' | 'channel'

function PlatformBadge({ platform }: { platform: 'youtube' | 'bilibili' }) {
  if (platform === 'youtube') {
    return (
      <span className="inline-flex shrink-0 items-center rounded bg-red-500/15 px-1.5 py-0.5 text-[10.5px] font-medium text-red-600 dark:text-red-400">
        YouTube
      </span>
    )
  }
  return (
    <span className="inline-flex shrink-0 items-center rounded bg-sky-500/15 px-1.5 py-0.5 text-[10.5px] font-medium text-sky-600 dark:text-sky-400">
      B站
    </span>
  )
}

export function VideoSearchPanel({
  folders,
  defaultType = 'video',
  onSubscribed,
  onVideoAdded,
}: {
  folders: string[]
  defaultType?: SearchType
  onSubscribed?: (feed: Feed) => void
  onVideoAdded?: (articleId: string) => void
}) {
  const { notify } = useShell()
  const [q, setQ] = useState('')
  const [platform, setPlatform] = useState<SearchPlatform>('all')
  const [kind, setKind] = useState<SearchType>(defaultType)
  const [folder, setFolder] = useState('技术视频')
  const [loading, setLoading] = useState(false)
  const [searched, setSearched] = useState(false)
  const [items, setItems] = useState<VideoSearchItem[]>([])
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [reqErr, setReqErr] = useState('')
  const [busyKey, setBusyKey] = useState<Record<string, boolean>>({})
  const [subChannels, setSubChannels] = useState<Record<string, boolean>>({})
  const [addedVideos, setAddedVideos] = useState<Record<string, boolean>>({})

  const runSearch = useCallback(
    async (nextQ: string, nextPlatform: SearchPlatform, nextKind: SearchType) => {
      const trimmed = nextQ.trim()
      if (!trimmed) return
      setLoading(true)
      setReqErr('')
      setErrors({})
      try {
        const res = await videoApi.search(trimmed, nextPlatform, nextKind, 14)
        setItems(res.items || [])
        setErrors(res.errors || {})
        setSearched(true)
      } catch (e: unknown) {
        setReqErr(e instanceof Error ? e.message : '搜索失败')
        setItems([])
        setSearched(true)
      } finally {
        setLoading(false)
      }
    },
    [],
  )

  const channelKey = (platformName: string, id: string, url: string) => `${platformName}:${id || url}`

  const subscribeChannel = async (item: VideoSearchItem) => {
    const targetURL = item.type === 'channel' ? item.feed_url || item.url : item.channel_feed || item.channel_url || ''
    if (!targetURL) {
      notify('未能解析该作者的频道地址', true)
      return
    }
    const cid = item.type === 'channel' ? item.id : item.channel_id || ''
    const title = item.type === 'channel' ? item.title : item.author || ''
    const ckey = channelKey(item.platform, cid, targetURL)
    setBusyKey((m) => ({ ...m, ['sub:' + ckey]: true }))
    try {
      const feed = await rssApi.subscribe({
        kind: item.platform,
        url: targetURL,
        title,
        folder: folder.trim() || '技术视频',
      })
      setSubChannels((m) => ({ ...m, [ckey]: true }))
      notify('已订阅频道：' + feedTitle(feed))
      onSubscribed?.(feed)
    } catch (e: any) {
      if (e?.status === 409) {
        setSubChannels((m) => ({ ...m, [ckey]: true }))
        notify('该频道已在订阅列表中')
      } else {
        notify('订阅频道失败：' + (e?.message || '未知错误'), true)
      }
    } finally {
      setBusyKey((m) => ({ ...m, ['sub:' + ckey]: false }))
    }
  }

  const addVideo = async (item: VideoSearchItem) => {
    const vkey = `${item.platform}:${item.id}`
    setBusyKey((m) => ({ ...m, ['vid:' + vkey]: true }))
    try {
      const r = await videoApi.paste(item.url, item.title, {
        author: item.author,
        thumbnail: item.thumbnail,
        duration_s: item.duration_s,
      })
      setAddedVideos((m) => ({ ...m, [vkey]: true }))
      notify('已添加到视频订阅：' + item.title)
      onVideoAdded?.(r.article.id)
    } catch (e: any) {
      notify('添加视频失败：' + (e?.message || '未知错误'), true)
    } finally {
      setBusyKey((m) => ({ ...m, ['vid:' + vkey]: false }))
    }
  }

  const errorEntries = Object.entries(errors).filter(([, msg]) => Boolean(msg))

  return (
    <div className="space-y-3">
      <form
        className="flex gap-2"
        onSubmit={(e) => {
          e.preventDefault()
          void runSearch(q, platform, kind)
        }}
      >
        <div className="relative min-w-0 flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
          <input
            autoFocus
            className="ui-input pl-8"
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder={kind === 'channel' ? '搜索 YouTube 频道或 B站 UP 主名称…' : '搜索 YouTube / B站视频关键词…'}
          />
        </div>
        <button type="submit" disabled={loading || !q.trim()} className="ui-btn ui-btn-primary shrink-0">
          {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Search className="h-3.5 w-3.5" />}
          搜索
        </button>
      </form>

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <Segmented
            value={kind}
            onChange={(v) => {
              setKind(v)
              if (q.trim()) void runSearch(q, platform, v)
            }}
            options={[
              { value: 'video', label: '视频' },
              { value: 'channel', label: '频道 / UP主' },
            ]}
          />
          <Segmented
            value={platform}
            onChange={(v) => {
              setPlatform(v)
              if (q.trim()) void runSearch(q, v, kind)
            }}
            options={[
              { value: 'all', label: '全部平台' },
              { value: 'youtube', label: 'YouTube' },
              { value: 'bilibili', label: 'B站' },
            ]}
          />
        </div>
        <label className="flex items-center gap-1.5 text-[12px] text-muted">
          <span className="shrink-0">订阅分组</span>
          <input
            className="ui-input ui-input-sm w-28"
            value={folder}
            onChange={(e) => setFolder(e.target.value)}
            list="rss-video-search-folders"
            placeholder="技术视频"
            maxLength={60}
          />
          <datalist id="rss-video-search-folders">
            {Array.from(new Set(['技术视频', '视频', ...folders])).map((f) => (
              <option key={f} value={f} />
            ))}
          </datalist>
        </label>
      </div>

      {reqErr && (
        <Notice tone="error" icon={AlertTriangle}>
          {reqErr}
        </Notice>
      )}

      {errorEntries.length > 0 && (
        <Notice tone="warn" icon={AlertTriangle}>
          <div className="space-y-0.5 text-[12px]">
            {errorEntries.map(([plat, msg]) => (
              <div key={plat}>
                <span className="font-medium">{plat === 'youtube' ? 'YouTube' : 'B站'}：</span>
                {msg}
              </div>
            ))}
          </div>
        </Notice>
      )}

      {loading ? (
        <div className="space-y-2.5 rounded-md border border-hairline p-3">
          {Array.from({ length: 4 }, (_, i) => (
            <div key={i} className="flex items-center gap-3">
              <div className="ui-skeleton h-14 w-24 shrink-0 rounded" />
              <div className="flex-1 space-y-2">
                <div className="ui-skeleton h-3.5 w-3/4" />
                <div className="ui-skeleton h-3 w-1/2" />
              </div>
            </div>
          ))}
        </div>
      ) : !searched ? (
        <div className="rounded-md border border-dashed border-hairline px-4 py-8 text-center text-[12.5px] leading-relaxed text-muted">
          输入关键词搜索 YouTube 与 B站视频或频道。搜到的频道可直接订阅，单条视频可一键加入「单个视频」订阅或顺手订阅其作者频道。
        </div>
      ) : items.length === 0 ? (
        <EmptyState
          icon={kind === 'channel' ? Tv : Video}
          title="未找到匹配结果"
          description="可以尝试更换关键词、切换平台，或使用「粘贴链接」直接添加。"
        />
      ) : (
        <ul className="max-h-[420px] divide-y divide-hairline-soft overflow-y-auto rounded-md border border-hairline">
          {items.map((it) => {
            const cTarget = it.type === 'channel' ? it.feed_url || it.url : it.channel_feed || it.channel_url || ''
            const cID = it.type === 'channel' ? it.id : it.channel_id || ''
            const cKey = channelKey(it.platform, cID, cTarget)
            const isSub = Boolean(it.subscribed || subChannels[cKey])
            const subBusy = Boolean(busyKey['sub:' + cKey])
            const vKey = `${it.platform}:${it.id}`
            const isAdded = Boolean(it.added || addedVideos[vKey])
            const vidBusy = Boolean(busyKey['vid:' + vKey])

            if (it.type === 'channel') {
              return (
                <li key={`${it.platform}:ch:${it.id}`} className="flex items-center gap-3 px-3 py-2.5">
                  {it.thumbnail ? (
                    <img
                      src={it.thumbnail}
                      alt=""
                      loading="lazy"
                      referrerPolicy="no-referrer"
                      className="h-11 w-11 shrink-0 rounded-full border border-hairline object-cover"
                    />
                  ) : (
                    <div className="flex h-11 w-11 shrink-0 items-center justify-center rounded-full bg-surface-strong text-muted">
                      <Tv className="h-5 w-5" />
                    </div>
                  )}
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5">
                      <PlatformBadge platform={it.platform} />
                      <span className="truncate text-[13px] font-medium text-ink" title={it.title}>
                        {it.title}
                      </span>
                    </div>
                    {it.stats && <div className="mt-0.5 truncate text-[11.5px] text-muted">{it.stats}</div>}
                    {it.description && <div className="mt-0.5 line-clamp-1 text-[11.5px] text-muted-soft">{it.description}</div>}
                  </div>
                  <div className="flex shrink-0 items-center gap-1">
                    {it.url && (
                      <a
                        href={it.url}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="ui-icon-btn h-7 w-7"
                        title="打开频道主页"
                        aria-label="打开频道主页"
                      >
                        <ExternalLink className="h-3.5 w-3.5" />
                      </a>
                    )}
                    {isSub ? (
                      <span className="inline-flex h-7 items-center gap-1 px-2 text-[12px] text-tone-ok">
                        <Check className="h-3.5 w-3.5" /> 已订阅
                      </span>
                    ) : (
                      <button
                        type="button"
                        disabled={subBusy}
                        onClick={() => void subscribeChannel(it)}
                        className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]"
                      >
                        {subBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
                        订阅频道
                      </button>
                    )}
                  </div>
                </li>
              )
            }

            return (
              <li key={`${it.platform}:vid:${it.id}`} className="flex items-start gap-3 px-3 py-2.5">
                <div className="relative h-16 w-28 shrink-0 overflow-hidden rounded border border-hairline bg-surface-strong">
                  {it.thumbnail ? (
                    <img
                      src={it.thumbnail}
                      alt=""
                      loading="lazy"
                      referrerPolicy="no-referrer"
                      className="h-full w-full object-cover"
                    />
                  ) : (
                    <div className="flex h-full w-full items-center justify-center text-muted">
                      <Video className="h-5 w-5" />
                    </div>
                  )}
                  {it.duration_text && (
                    <span className="absolute bottom-1 right-1 rounded bg-black/75 px-1 py-0.5 font-mono text-[10px] leading-none text-white">
                      {it.duration_text}
                    </span>
                  )}
                </div>
                <div className="min-w-0 flex-1">
                  <div className="flex items-start gap-1.5">
                    <PlatformBadge platform={it.platform} />
                    <a
                      href={it.url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="line-clamp-2 text-[13px] font-medium leading-snug text-ink hover:text-primary"
                      title={it.title}
                    >
                      {it.title}
                    </a>
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11.5px] text-muted-soft">
                    {it.author && <span className="truncate font-medium text-muted">{it.author}</span>}
                    {it.stats && (
                      <>
                        {it.author && <span>·</span>}
                        <span>{it.stats}</span>
                      </>
                    )}
                    {it.published && (
                      <>
                        <span>·</span>
                        <span>{it.published}</span>
                      </>
                    )}
                  </div>
                  <div className="mt-2 flex flex-wrap items-center gap-1.5">
                    <button
                      type="button"
                      disabled={vidBusy}
                      onClick={() => void addVideo(it)}
                      className={`ui-btn h-7 px-2.5 text-[12px] ${isAdded ? '' : 'ui-btn-primary'}`}
                    >
                      {vidBusy ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin" />
                      ) : isAdded ? (
                        <Play className="h-3.5 w-3.5" />
                      ) : (
                        <Plus className="h-3.5 w-3.5" />
                      )}
                      {isAdded ? '已添加 · 打开' : '添加视频'}
                    </button>
                    {cTarget &&
                      (isSub ? (
                        <span className="inline-flex h-7 items-center gap-1 px-1.5 text-[11.5px] text-tone-ok">
                          <Check className="h-3.5 w-3.5" /> 已订阅频道
                        </span>
                      ) : (
                        <button
                          type="button"
                          disabled={subBusy}
                          onClick={() => void subscribeChannel(it)}
                          className="ui-btn h-7 px-2.5 text-[12px]"
                          title={it.author ? `订阅「${it.author}」频道` : '订阅该频道'}
                        >
                          {subBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <UserPlus className="h-3.5 w-3.5" />}
                          订阅频道
                        </button>
                      ))}
                  </div>
                </div>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
