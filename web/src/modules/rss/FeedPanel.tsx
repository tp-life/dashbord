import { useMemo, useState } from 'react'
import { AlertCircle, Bookmark, ChevronRight, Highlighter, Inbox, Layers, Library, ListFilter, MoreHorizontal, Newspaper, Sparkles, Star, Video, Webhook } from 'lucide-react'
import { useViewLater } from '../../shell/later'
import { feedTitle, selectionKey, type Feed, type Selection } from './api'

function Count({ n, active }: { n: number; active?: boolean }) {
  if (!n) return null
  return <span className={`ml-auto shrink-0 font-mono text-[11px] tabular-nums ${active ? 'text-body' : 'text-muted-soft'}`}>{n > 999 ? '999+' : n}</span>
}

function useFolderOpen() {
  const [closed, setClosed] = useState<Record<string, boolean>>(() => {
    try {
      return JSON.parse(localStorage.getItem('dashbord_rss_closed') || '{}')
    } catch {
      return {}
    }
  })
  const toggle = (k: string) =>
    setClosed((c) => {
      const next = { ...c, [k]: !c[k] }
      try {
        localStorage.setItem('dashbord_rss_closed', JSON.stringify(next))
      } catch {
        // ignore
      }
      return next
    })
  return [closed, toggle] as const
}

/** Feed avatar: the first character of the title (no third-party favicon service). */
export function FeedIcon({ feed, className = 'h-4 w-4' }: { feed: Pick<Feed, 'kind' | 'title' | 'url'>; className?: string }) {
  if (feed.kind === 'qiaomu') return <Sparkles className={`${className} shrink-0 text-tone-warn`} strokeWidth={1.8} />
  if (feed.kind === 'push') return <Webhook className={`${className} shrink-0 text-primary`} strokeWidth={1.8} />
  if (feed.kind === 'youtube' || feed.kind === 'bilibili' || feed.kind === 'video_inbox') {
    return <Video className={`${className} shrink-0 text-primary`} strokeWidth={1.8} />
  }
  const ch = Array.from((feed.title || feed.url.replace(/^https?:\/\/(www\.)?/, '')).trim())[0] || '·'
  return (
    <span aria-hidden className={`${className} inline-flex shrink-0 items-center justify-center rounded-[3px] bg-surface-strong text-[9px] font-semibold uppercase leading-none text-muted`}>
      {ch}
    </span>
  )
}

/** Left column: smart views, then folders with their feeds. */
export function FeedPanel({
  feeds,
  selection,
  onSelect,
  onEditFeed,
  onEditFolder,
  onShowFailed,
  onRules,
  onDigest,
}: {
  feeds: Feed[] | null
  selection: Selection
  onSelect: (s: Selection) => void
  onEditFeed: (f: Feed) => void
  onEditFolder: (folder: string) => void
  onShowFailed: () => void
  onRules: () => void
  onDigest: () => void
}) {
  const [closed, toggle] = useFolderOpen()
  const { count: laterCount } = useViewLater()
  const cur = selectionKey(selection)
  const { groups, unread } = useMemo(() => {
    const groups = new Map<string, Feed[]>()
    let unread = 0
    for (const f of feeds || []) {
      unread += f.unread
      const k = f.folder
      if (!groups.has(k)) groups.set(k, [])
      groups.get(k)!.push(f)
    }
    return { groups, unread }
  }, [feeds])

  const smart = (s: Selection, label: string, Icon: any, n?: number) => {
    const active = cur === selectionKey(s)
    return (
      <button
        key={label}
        type="button"
        onClick={() => onSelect(s)}
        className={`flex h-8 w-full items-center gap-2 rounded-md px-2 text-left text-[13px] ${active ? 'bg-surface-strong font-medium text-ink' : 'text-body hover:bg-surface-strong/60'}`}
      >
        <Icon className="h-4 w-4 shrink-0 text-muted" strokeWidth={1.8} />
        {label}
        {n !== undefined && <Count n={n} active={active} />}
      </button>
    )
  }

  const feedRow = (f: Feed, indent: boolean) => {
    const active = cur === 'feed:' + f.id
    return (
      <div
        key={f.id}
        className={`group flex min-h-8 items-center gap-1.5 rounded-md py-0.5 pr-1 text-[13px] sm:h-7 sm:min-h-0 sm:py-0 ${active ? 'bg-surface-strong font-medium text-ink' : 'text-body hover:bg-surface-strong/60'}`}
        style={{ paddingLeft: indent ? 22 : 8 }}
      >
        <button type="button" onClick={() => onSelect({ kind: 'feed', id: f.id })} className="flex min-w-0 flex-1 items-center gap-1.5 text-left" title={f.last_error ? '抓取失败：' + f.last_error : feedTitle(f)}>
          <FeedIcon feed={f} className="h-3.5 w-3.5" />
          <span className={`truncate ${f.unread ? '' : 'text-muted'}`}>{feedTitle(f)}</span>
          {f.last_error && <AlertCircle className="h-3 w-3 shrink-0 text-tone-warn" aria-label="抓取失败" />}
          <span className="ml-auto sm:group-hover:hidden">
            <Count n={f.unread} active={active} />
          </span>
        </button>
        <button type="button" aria-label="订阅设置" title="订阅设置" onClick={() => onEditFeed(f)} className="flex h-6 w-6 shrink-0 items-center justify-center rounded text-muted hover:bg-surface-strong hover:text-ink sm:hidden sm:h-5 sm:w-5 sm:group-hover:flex">
          <MoreHorizontal className="h-3.5 w-3.5" />
        </button>
      </div>
    )
  }

  const folderBlock = (name: string, list: Feed[]) => {
    const key = 'folder:' + name
    const isClosed = !!closed[key]
    const active = cur === selectionKey({ kind: 'folder', folder: name })
    const n = list.reduce((s, f) => s + f.unread, 0)
    return (
      <div key={key} className="mt-1">
        <div className={`group flex min-h-8 items-center gap-0.5 rounded-md py-0.5 pr-1 text-[13px] sm:h-7 sm:min-h-0 sm:py-0 ${active ? 'bg-surface-strong font-medium text-ink' : 'text-body hover:bg-surface-strong/60'}`}>
          <button type="button" aria-label={isClosed ? '展开' : '收起'} onClick={() => toggle(key)} className="flex h-6 w-6 shrink-0 items-center justify-center rounded text-muted-soft hover:text-ink sm:h-5 sm:w-5">
            <ChevronRight className={`h-3.5 w-3.5 transition-transform duration-[var(--duration-fast)] ${isClosed ? '' : 'rotate-90'}`} />
          </button>
          <button type="button" onClick={() => onSelect({ kind: 'folder', folder: name })} className="flex min-w-0 flex-1 items-center gap-1.5 text-left">
            <span className="truncate">{name}</span>
            <span className="ml-auto sm:group-hover:hidden">
              <Count n={n} active={active} />
            </span>
          </button>
          {name && (
            <button type="button" aria-label="分组设置" title="重命名或取消分组" onClick={() => onEditFolder(name)} className="flex h-6 w-6 shrink-0 items-center justify-center rounded text-muted hover:bg-surface-strong hover:text-ink sm:hidden sm:h-5 sm:w-5 sm:group-hover:flex">
              <MoreHorizontal className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
        {!isClosed && list.map((f) => feedRow(f, true))}
      </div>
    )
  }

  const folders = [...groups.keys()].filter((k) => k).sort((a, b) => a.localeCompare(b, 'zh'))
  const loose = groups.get('') || []
  const failed = (feeds || []).filter((f) => f.last_error).length

  return (
    <div className="space-y-0.5">
      {smart({ kind: 'unread' }, '未读', Inbox, unread)}
      {smart({ kind: 'later' }, '稍后查看', Bookmark, laterCount)}
      {smart({ kind: 'all' }, '全部文章', Layers)}
      {smart({ kind: 'starred' }, '收藏', Star)}
      {smart({ kind: 'books' }, '书架', Library)}
      {smart({ kind: 'highlights' }, '划线', Highlighter)}
      {!!feeds?.length && (
        <button type="button" onClick={onDigest} className="flex h-8 w-full items-center gap-2 rounded-md px-2 text-left text-[13px] text-body hover:bg-surface-strong/60">
          <Newspaper className="h-4 w-4 shrink-0 text-muted" strokeWidth={1.8} />
          未读简报
        </button>
      )}
      {feeds === null ? (
        <div className="space-y-2 px-2 pt-4">
          <div className="ui-skeleton h-4 w-3/4" />
          <div className="ui-skeleton h-4 w-1/2" />
        </div>
      ) : feeds.length === 0 ? (
        <div className="px-2 pt-4 text-[12px] leading-relaxed text-muted-soft">还没有订阅。点上面的「添加订阅」，可以输入地址、从目录里挑，或者导入 OPML。</div>
      ) : (
        <>
          <div className="flex items-center justify-between pb-1 pl-2 pr-1 pt-4">
            <span className="ui-eyebrow">订阅</span>
            <button type="button" onClick={onRules} title="订阅规则：自动静音或加入稍后查看" className="inline-flex items-center gap-1 rounded px-1 py-0.5 text-[11px] text-muted hover:bg-surface-strong hover:text-ink">
              <ListFilter className="h-3 w-3" /> 规则
            </button>
          </div>
          {failed > 0 && (
            <button type="button" onClick={onShowFailed} className="mb-1 flex w-full items-center gap-1.5 rounded-md bg-tone-warn-soft px-2 py-1.5 text-left text-[12px] text-tone-warn hover:underline">
              <AlertCircle className="h-3.5 w-3.5 shrink-0" /> {failed} 个订阅抓取失败
            </button>
          )}
          {folders.map((k) => folderBlock(k, groups.get(k)!))}
          {loose.map((f) => feedRow(f, false))}
        </>
      )}
    </div>
  )
}
