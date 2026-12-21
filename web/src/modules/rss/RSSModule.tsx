import { SlotActionBar, SlotCardHost } from '../../components/SlotHost'
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { BookmarkPlus, GraduationCap, Headphones, Highlighter, Languages, Layers, Lightbulb, ListFilter, Loader2, MessageSquareQuote, NotebookPen, Newspaper, Plus, RefreshCw, Rss, Settings2, Sparkles, StickyNote, Video } from 'lucide-react'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { PasteVideoDialog, VideoReader, type StudyDialogTab } from './VideoReader'
import { ShellLayout } from '../../shell/Layout'
import { moduleSettingsTab, useRegisterCommands, useRegisterSearch, useSettingsChanged, useShell, type CommandItem } from '../../shell/context'
import { useVideoPlayer } from '../../shell/video'
import { useFeatures } from '../../shell/features'
import { useLiveEvent } from '../../shell/live'
import { ArticleList, type ListState } from './ArticleList'
import { StarredList } from './StarredList'
import { FeedPanel } from './FeedPanel'
import { collectApi, collectLookup, openCollectItem, resolveRSSArticle, type CollectItem } from '../collect/api'
import { Reader, ReaderEmpty } from './Reader'
import { QuoteToNoteDialog } from './NoteTarget'
import { BooksView } from './books/Shelf'
import { canListenFromSelection, listenFromSelection } from './listen/article'
import { CompanionPanel, SELECTION_PROMPTS, useSelectionToolbar, type SelectionAction } from './Companion'
import { FailedFeedsDialog, FeedDialog, FolderDialog, SubscribeDialog } from './dialogs'
import { searchReading } from './search'
import { HighlightsView } from './HighlightsView'
import { RulesDialog } from './RulesDialog'
import { DigestDialog } from './DigestDialog'
import { articleMarker } from './useArticleMarks'
import { loadPen, Swatches } from './annotateUI'
import { articleTitle, DEFAULT_RSS_SETTINGS, feedTitle, openArticle, parseSelection, quoteMarkdown, rssApi, selectionKey, videoApi, type Article, type ArticleDetail, type Feed, type ReadingVersion, type RSSSettings, type Selection, type VersionResult } from './api'

/** Hooks other features (AI, notes) plug into the reader with. */
export interface ReaderPlugins {
  /** Extra actions in the selection toolbar (e.g. quote into a note). */
  selectionActions?: (text: string, articleId: string) => SelectionAction[]
  toolbar?: (a: ArticleDetail, v: VersionResult | null) => ReactNode
  aside?: ReactNode
  versions?: (a: ArticleDetail) => ReadingVersion[]
  onBodyReady?: (el: HTMLElement, a: ArticleDetail) => void
}

function useMediaQuery(q: string) {
  const [match, setMatch] = useState(() => window.matchMedia(q).matches)
  useEffect(() => {
    const mq = window.matchMedia(q)
    const on = () => setMatch(mq.matches)
    mq.addEventListener('change', on)
    return () => mq.removeEventListener('change', on)
  }, [q])
  return match
}

function parseRoute(): { sel: Selection; id: string } | null {
  const raw = window.location.hash.replace(/^#\/?/, '')
  const [mod, sel = '', id = ''] = raw.split('/')
  if (mod !== 'rss') return null
  return { sel: parseSelection(sel), id }
}

function readRoute(): { sel: Selection; id: string } {
  return parseRoute() ?? { sel: { kind: 'unread' }, id: '' }
}

function writeRoute(sel: Selection, id: string) {
  const next = `#rss/${selectionKey(sel)}${id ? '/' + id : ''}`
  if (window.location.hash !== next) window.history.replaceState(null, '', next)
}

const isTyping = (e: KeyboardEvent) => {
  const t = e.target as HTMLElement | null
  return !!t && (t.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(t.tagName))
}

/** "阅读" module: feeds | article list | reader. */
export function RSSModule({ active, plugins }: { active: boolean; plugins?: ReaderPlugins }) {
  const { notify, confirm, openPanelSettings, closeSidebar } = useShell()
  const { enabled: featureEnabled } = useFeatures()
  const [feeds, setFeeds] = useState<Feed[] | null>(null)
  const [sel, setSel] = useState<Selection>(() => readRoute().sel)
  const [activeId, setActiveId] = useState(() => readRoute().id)
  const [unreadOnly, setUnreadOnly] = useState(() => localStorage.getItem('dashbord_rss_unread_only') !== '0')
  const [q, setQ] = useState('')
  const [query, setQuery] = useState('')
  const [list, setList] = useState<ListState>({ items: null, next: '', loading: false })
  const [hasNew, setHasNew] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const [settings, setSettings] = useState<RSSSettings>(DEFAULT_RSS_SETTINGS)
  const [dialog, setDialog] = useState<
    { kind: 'subscribe' } | { kind: 'failed' } | { kind: 'rules'; feed?: Feed } | { kind: 'digest' } | { kind: 'feed'; feed: Feed } | { kind: 'folder'; folder: string } | { kind: 'quote'; markdown: string; title: string } | null
  >(null)
  const articleRef = useRef<ArticleDetail | null>(null)
  const [savingNote, setSavingNote] = useState(false)
  const [cardSource, setCardSource] = useState<{ title: string; text: string; id: string; url: string } | null>(null)
  const [pasteVideoOpen, setPasteVideoOpen] = useState<false | StudyDialogTab>(false)
  const [knownVideoIds, setKnownVideoIds] = useState<Record<string, boolean>>({})
  const videoPlayer = useVideoPlayer()
  const [companion, setCompanion] = useState(() => localStorage.getItem('dashbord_rss_companion') === '1')
  const [ask, setAsk] = useState<{ quote: string; prompt?: string; seq: number } | null>(null)
  useEffect(() => {
    try {
      localStorage.setItem('dashbord_rss_companion', companion ? '1' : '0')
    } catch {
      // ignore
    }
  }, [companion])
  const askAI = useCallback((quote: string, prompt?: string) => {
    setCompanion(true)
    setAsk({ quote, prompt, seq: Date.now() })
  }, [])
  const collectOn = featureEnabled('collect')
  const selectionActions = useCallback(
    (_text: string): SelectionAction[] => [
      ...(articleMarker()
        ? [
            { label: '划线', icon: Highlighter, run: (_t: string, range?: Range) => range && articleMarker()?.mark(range) },
            { label: '批注', icon: StickyNote, run: (_t: string, range?: Range) => range && articleMarker()?.note(range) },
          ]
        : []),
      { label: '翻译', icon: Languages, run: (t) => askAI(t, SELECTION_PROMPTS.translate) },
      { label: '解释', icon: Lightbulb, run: (t) => askAI(t, SELECTION_PROMPTS.explain) },
      { label: '问 AI', icon: MessageSquareQuote, run: (t) => askAI(t) },
      {
        label: '引用到笔记',
        icon: NotebookPen,
        run: (t) => {
          const a = articleRef.current
          if (!a) return
          setDialog({ kind: 'quote', markdown: quoteMarkdown(t, { title: articleTitle(a), url: a.url, feed_title: a.feed_title }), title: articleTitle(a) })
        },
      },
      ...(collectOn
        ? [
            {
              label: '添加到收藏',
              icon: BookmarkPlus,
              run: (t: string) => {
                const a = articleRef.current
                if (!a) return
                collectApi.fromRSSExcerpt(a.id, { content: t }).then(
                  (r) => notify('已添加到收藏', { onClick: () => openCollectItem(r.item.id), actionLabel: '加标签/备注' }),
                  (e) => notify(`收藏失败：${e.message}`, true),
                )
              },
            },
          ]
        : []),
      ...(canListenFromSelection()
        ? [
            {
              label: '从这里听',
              icon: Headphones,
              run: (_t: string, range?: Range) => {
                if (!listenFromSelection(range)) notify('选中的文字不在正文里', true)
              },
            },
          ]
        : []),
      ...(plugins?.selectionActions?.(_text, activeIdRef.current) || []),
    ],
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [askAI, collectOn, notify, plugins],
  )
  const { attach, toolbar } = useSelectionToolbar(selectionActions, (range, done) =>
    articleMarker() ? (
      <div className="flex w-full justify-center py-0.5">
        <Swatches value={loadPen().color} onPick={(c) => (articleMarker()?.mark(range, c), done())} />
      </div>
    ) : null,
  )
  const activeIdRef = useRef('')
  const companionSubject = useCallback(() => {
    const a = articleRef.current
    if (!a || a.id !== activeIdRef.current) return { title: '' }
    const title = articleTitle(a)
    return { title, source: `${a.url ? `[${title.replace(/[[\]]/g, '\\$&')}](${a.url})` : title}${a.feed_title ? ' · ' + a.feed_title : ''}` }
  }, [])
  const totalRef = useRef(-1)
  const wide = useMediaQuery('(min-width: 1536px)')
  const listSeq = useRef(0)

  // ------------------------------------------------------------ data

  const loadFeeds = useCallback(async (markNew = false) => {
    try {
      const f = await rssApi.feeds()
      const total = f.reduce((s, x) => s + x.total, 0)
      if (markNew && totalRef.current >= 0 && total > totalRef.current) setHasNew(true)
      totalRef.current = total
      setFeeds(f)
    } catch {
      setFeeds((p) => p ?? [])
    }
  }, [])

  const lq = useMemo(() => ({ selection: sel, unreadOnly, q: query }), [sel, unreadOnly, query])
  const loadList = useCallback(async () => {
    const seq = ++listSeq.current
    if (lq.selection.kind === 'books' || lq.selection.kind === 'highlights' || (lq.selection.kind === 'starred' && collectOn)) return
    setList((l) => ({ ...l, loading: true, error: undefined }))
    try {
      const r = await rssApi.articles(lq)
      if (seq !== listSeq.current) return
      setList({ items: r.articles, next: r.next, loading: false })
      setHasNew(false)
    } catch (e: any) {
      if (seq !== listSeq.current) return
      setList((l) => ({ items: l.items ?? [], next: '', loading: false, error: e.message }))
    }
  }, [lq, collectOn])

  const loadMore = useCallback(async () => {
    if (list.loading || !list.next) return
    const seq = listSeq.current
    setList((l) => ({ ...l, loading: true }))
    try {
      const r = await rssApi.articles(lq, list.next)
      if (seq !== listSeq.current) return
      setList((l) => ({ items: [...(l.items || []), ...r.articles.filter((a) => !l.items?.some((x) => x.id === a.id))], next: r.next, loading: false }))
    } catch (e: any) {
      setList((l) => ({ ...l, loading: false, error: e.message }))
    }
  }, [list.loading, list.next, lq])

  useEffect(() => {
    if (!active) return
    loadFeeds()
    rssApi.settings().then(setSettings, () => {})
  }, [active, loadFeeds])
  // Saved in the settings center (阅读设置 / 接入令牌 › 新建推送源).
  useSettingsChanged(moduleSettingsTab('rss'), () => {
    loadFeeds()
    rssApi.settings().then(setSettings, () => {})
  })
  useEffect(() => {
    if (!active) return
    setList((l) => ({ ...l, items: null }))
    loadList()
  }, [active, loadList])
  useEffect(() => {
    const t = setTimeout(() => setQuery(q), 250)
    return () => clearTimeout(t)
  }, [q])
  useEffect(() => {
    try {
      localStorage.setItem('dashbord_rss_unread_only', unreadOnly ? '1' : '0')
    } catch {
      // ignore
    }
  }, [unreadOnly])

  const reloadTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const selKindRef = useRef(sel.kind)
  selKindRef.current = sel.kind
  useLiveEvent((m) => {
    if (!active) return
    if (m.type !== 'rss.changed' && m.type !== 'reset') return
    if (reloadTimer.current) clearTimeout(reloadTimer.current)
    reloadTimer.current = setTimeout(() => {
      loadFeeds(true)
      if (selKindRef.current === 'later') void loadList()
    }, 400)
  })

  // ------------------------------------------------------------ routing

  // Articles opened by link (#rss/…/<id>, e.g. 收藏 → 进入学习) may not be in the loaded list: ask
  // the server whether it is a video / audio study entry so it opens in the video workbench.
  useEffect(() => {
    if (!activeId || sel.kind === 'books' || knownVideoIds[activeId] !== undefined) return
    if ((list.items || []).some((x) => x.id === activeId)) return
    let live = true
    rssApi.article(activeId).then(
      (a) => {
        if (live) setKnownVideoIds((m) => ({ ...m, [activeId]: Boolean(a.video_id || a.media_kind === 'video' || a.media_kind === 'audio') }))
      },
      () => {},
    )
    return () => {
      live = false
    }
  }, [activeId, list.items, knownVideoIds])

  useEffect(() => {
    const onHash = () => {
      const r = parseRoute()
      if (!r) return
      setSel((s) => (selectionKey(s) === selectionKey(r.sel) ? s : r.sel))
      setActiveId(r.id)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])
  useEffect(() => {
    if (!active) return
    // Becoming active through a link: follow the selection & article it names instead of overwriting it.
    const r = parseRoute()
    if (r) {
      const selDiff = selectionKey(sel) !== selectionKey(r.sel)
      const idDiff = r.id !== activeId
      if (selDiff || idDiff) {
        if (selDiff) setSel(r.sel)
        if (idDiff) setActiveId(r.id)
        return
      }
    }
    writeRoute(sel, activeId)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active])
  useEffect(() => {
    if (active) writeRoute(sel, activeId)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sel, activeId])

  // ------------------------------------------------------------ actions

  const itemsRef = useRef<Article[] | null>(null)
  itemsRef.current = list.items
  const markLocal = useCallback((id: string, s: { read?: boolean; starred?: boolean }) => {
    const cur = itemsRef.current?.find((a) => a.id === id)
    setList((l) => ({ ...l, items: l.items?.map((a) => (a.id === id ? { ...a, ...s } : a)) ?? null }))
    if (cur && s.read !== undefined && cur.read !== s.read) {
      setFeeds((fs) => fs?.map((f) => (f.id === cur.feed_id ? { ...f, unread: Math.max(0, f.unread + (s.read ? -1 : 1)) } : f)) ?? null)
    }
  }, [])

  const open = useCallback(
    (a: Article) => {
      setActiveId(a.id)
      if (!a.read) {
        markLocal(a.id, { read: true })
        rssApi.setState(a.id, { read: true }).catch(() => markLocal(a.id, { read: false }))
      }
    },
    [markLocal],
  )

  // 收藏 view (collect enabled): the list shows collect items from 阅读, clicking one opens its local article.
  const collectView = sel.kind === 'starred' && featureEnabled('collect')
  const [activeCollectId, setActiveCollectId] = useState('')
  useEffect(() => {
    if (!collectView || !activeId) {
      if (!activeId) setActiveCollectId('')
      return
    }
    let live = true
    collectApi.lookupRSS([activeId]).then(
      (r) => {
        const cid = r.found[activeId]
        if (live && cid) setActiveCollectId((cur) => cur || cid)
      },
      () => {},
    )
    return () => {
      live = false
    }
  }, [collectView, activeId])
  const openCollected = useCallback(
    async (it: CollectItem) => {
      setActiveCollectId(it.id)
      const aid = await resolveRSSArticle(it)
      if (!aid) {
        notify('本机阅读里没有这篇文章（未订阅该源或已被清理），已打开收藏详情')
        openCollectItem(it.id)
        return
      }
      if (it.kind === 'video') setKnownVideoIds((m) => ({ ...m, [aid]: true }))
      setActiveId(aid)
    },
    [notify],
  )

  const select = (s: Selection) => {
    setSel(s)
    setActiveId('')
    setActiveCollectId('')
    setQ('')
    setQuery('')
  }

  const refresh = useCallback(async () => {
    setRefreshing(true)
    try {
      const feedId = sel.kind === 'feed' ? sel.id : undefined
      const r = await rssApi.refresh(feedId)
      notify(r.failed ? `已刷新，新文章 ${r.added} 篇；${r.failed} 个订阅抓取失败` : `已刷新，新文章 ${r.added} 篇`, r.failed > 0)
      await loadFeeds()
      await loadList()
    } catch (e: any) {
      notify('刷新失败：' + e.message, true)
    } finally {
      setRefreshing(false)
    }
  }, [sel, notify, loadFeeds, loadList])

  const listTitle = useMemo(() => {
    switch (sel.kind) {
      case 'all':
        return '全部文章'
      case 'unread':
        return '未读'
      case 'starred':
        return '收藏'
      case 'later':
        return '稍后查看'
      case 'books':
        return '书架'
      case 'highlights':
        return '划线'
      case 'folder':
        return sel.folder
      case 'feed': {
        const f = feeds?.find((x) => x.id === sel.id)
        return f ? feedTitle(f) : '订阅'
      }
    }
  }, [sel, feeds])

  const markAll = () => {
    const first = list.items?.[0]
    // 稍后查看 is ordered by when articles were added, not by when they were published.
    const newest = sel.kind === 'later' ? first?.later_at || first?.sort_at : first?.sort_at
    confirm({
      title: query.trim() ? `把「${listTitle}」里搜索「${query.trim()}」的结果全部标为已读？` : `把「${listTitle}」全部标为已读？`,
      description: '只影响当前列表范围内、目前已经抓取到的文章。',
      confirmLabel: '全部标为已读',
      onConfirm: async () => {
        try {
          const r = await rssApi.markRead(sel, newest, query)
          const undo = () =>
            rssApi.markUnread(r.ids || []).then(
              () => (notify('已恢复为未读'), loadFeeds(), loadList()),
              (e) => notify('撤销失败：' + e.message, true),
            )
          notify(`已将 ${r.marked} 篇标为已读`, r.ids?.length ? { onClick: () => void undo(), actionLabel: '撤销' } : undefined)
          const done = r.ids && new Set(r.ids)
          setList((l) => ({ ...l, items: l.items?.map((a) => (!done || done.has(a.id) ? { ...a, read: true } : a)) ?? null }))
          loadFeeds()
        } catch (e: any) {
          notify('操作失败：' + e.message, true)
        }
      },
    })
  }

  const step = useCallback(
    (d: 1 | -1) => {
      const items = list.items || []
      if (!items.length) return
      const i = items.findIndex((a) => a.id === activeId)
      const next = items[i < 0 ? 0 : Math.min(items.length - 1, Math.max(0, i + d))]
      if (next) open(next)
      if (i >= items.length - 5) loadMore()
    },
    [list.items, activeId, open, loadMore],
  )

  // Keyboard shortcuts (only while the reader is visible and nothing is being typed).
  useEffect(() => {
    if (!active) return
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey || isTyping(e) || dialog || document.querySelector('[role="dialog"]')) return
      if (selKindRef.current === 'books' || selKindRef.current === 'highlights') return
      const cur = list.items?.find((a) => a.id === activeId)
      switch (e.key) {
        case 'j':
          step(1)
          break
        case 'k':
          step(-1)
          break
        case 's':
          if (cur && featureEnabled('collect')) {
            const found = collectLookup.rss(cur.id)
            if (found) openCollectItem(found)
            else
              collectApi.fromRSS(cur.id).then(
                (r) => {
                  collectLookup.setRSS(cur.id, r.item.id)
                  notify('已收藏', { onClick: () => openCollectItem(r.item.id), actionLabel: '加标签/备注' })
                },
                (err) => notify(`收藏失败：${err.message}`, true),
              )
          } else if (cur) {
            markLocal(cur.id, { starred: !cur.starred })
            rssApi.setState(cur.id, { starred: !cur.starred }).catch(() => {})
          }
          break
        case 'm':
          if (cur) {
            markLocal(cur.id, { read: !cur.read })
            rssApi.setState(cur.id, { read: !cur.read }).catch(() => {})
          }
          break
        case 'o':
          if (cur?.url) window.open(cur.url, '_blank', 'noopener,noreferrer')
          break
        case 'r':
          refresh()
          break
        case '/':
          document.getElementById('rss-search')?.focus()
          break
        case 'a':
          setCompanion((v) => !v)
          break
        default:
          return
      }
      e.preventDefault()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [active, list.items, activeId, dialog, step, markLocal, refresh, featureEnabled, notify])

  const folders = useMemo(() => [...new Set((feeds || []).map((f) => f.folder).filter(Boolean))].sort(), [feeds])

  // ------------------------------------------------------------ shell integration

  const commands = useMemo<CommandItem[]>(
    () => [
      { id: 'rss.subscribe', category: '阅读', title: '添加订阅', icon: Plus, module: 'rss', run: () => setDialog({ kind: 'subscribe' }) },
      { id: 'rss.videoSearch', category: '阅读', title: '搜索 YouTube 视频与频道', icon: Video, module: 'rss', run: () => setPasteVideoOpen('search') },
      { id: 'rss.study', category: '阅读', title: '转写学习：播客单集、音频或视频链接', icon: GraduationCap, module: 'rss', run: () => setPasteVideoOpen('podcast') },
      { id: 'rss.refresh', category: '阅读', title: '刷新所有订阅', icon: RefreshCw, module: 'rss', run: () => void refresh() },
      { id: 'rss.digest', category: '阅读', title: '未读简报', icon: Newspaper, module: 'rss', run: () => setDialog({ kind: 'digest' }) },
      { id: 'rss.rules', category: '阅读', title: '订阅规则', icon: ListFilter, module: 'rss', run: () => setDialog({ kind: 'rules' }) },
      { id: 'rss.highlights', category: '阅读', title: '划线', icon: Highlighter, module: 'rss', run: () => void (window.location.hash = '#rss/highlights') },
      { id: 'rss.settings', category: '阅读', title: '阅读设置', icon: Settings2, module: 'rss', run: () => openPanelSettings(moduleSettingsTab('rss')) },
    ],
    [refresh, openPanelSettings],
  )
  useRegisterCommands('rss', commands)
  useRegisterSearch('rss', searchReading)

  activeIdRef.current = activeId
  if (!active) return null
  const unreadTotal = (feeds || []).reduce((s, f) => s + f.unread, 0)
  return (
    <ShellLayout
      bleed
      actions={
        <div className="flex gap-1.5 w-full">
          <button type="button" className="ui-btn ui-btn-primary flex-1" onClick={() => setDialog({ kind: 'subscribe' })}>
            <Plus className="h-3.5 w-3.5" /> 添加订阅
          </button>
          <button type="button" className="ui-btn shrink-0" title="搜索或添加 YouTube 视频与频道" aria-label="视频搜索与添加" onClick={() => setPasteVideoOpen('search')}>
            <Video className="h-3.5 w-3.5" />
          </button>
          <button type="button" className="ui-btn shrink-0" title="转写学习：挑播客单集，或粘贴音频 / 视频链接" aria-label="转写学习" onClick={() => setPasteVideoOpen('podcast')}>
            <GraduationCap className="h-3.5 w-3.5" />
          </button>
        </div>
      }
      nav={
        <FeedPanel
          feeds={feeds}
          selection={sel}
          onSelect={(s) => {
            select(s)
            closeSidebar()
          }}
          onEditFeed={(feed) => setDialog({ kind: 'feed', feed })}
          onRules={() => setDialog({ kind: 'rules' })}
          onDigest={() => setDialog({ kind: 'digest' })}
          onShowFailed={() => setDialog({ kind: 'failed' })}
          onEditFolder={(folder) => setDialog({ kind: 'folder', folder })}
        />
      }
      footer={
        <div className="flex items-center justify-between gap-2">
          <span className="inline-flex items-center gap-1.5">
            <Rss className="h-3.5 w-3.5" />
            {feeds ? `${feeds.length} 个订阅 · ${unreadTotal} 未读` : '加载中…'}
          </span>
          <button type="button" onClick={() => openPanelSettings(moduleSettingsTab('rss'))} className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 hover:bg-surface-strong hover:text-ink" title="阅读设置">
            <Settings2 className="h-3.5 w-3.5" /> 设置
          </button>
        </div>
      }
    >
      {sel.kind === 'books' ? (
        <BooksView activeId={activeId} onOpen={setActiveId} />
      ) : sel.kind === 'highlights' ? (
        <HighlightsView />
      ) : (
      <div className="flex h-full">
        <div className={`h-full w-full shrink-0 xl:block xl:w-[360px] ${activeId ? 'hidden' : 'block'}`}>
          {collectView ? (
            <StarredList activeId={activeCollectId} onOpen={openCollected} />
          ) : (
          <ArticleList
            title={listTitle}
            state={list}
            activeId={activeId}
            unreadOnly={unreadOnly}
            showUnreadToggle={sel.kind !== 'unread' && sel.kind !== 'starred' && sel.kind !== 'later'}
            q={q}
            hasNew={hasNew}
            refreshing={refreshing}
            onQ={setQ}
            onUnreadOnly={setUnreadOnly}
            onOpen={open}
            onMore={loadMore}
            onMarkAll={markAll}
            onRefresh={refresh}
            onShowNew={loadList}
          />
          )}
        </div>
        <div className={`h-full min-w-0 flex-1 bg-canvas ${activeId ? 'block' : 'hidden xl:block'}`}>
          {activeId ? (
            (list.items || []).find((x) => x.id === activeId)?.media_kind === 'video' ||
            (list.items || []).find((x) => x.id === activeId)?.media_kind === 'audio' ||
            knownVideoIds[activeId] ||
            videoPlayer.track?.articleId === activeId ? (
              <VideoReader
                key={activeId}
                id={activeId}
                onBack={() => setActiveId('')}
                onState={markLocal}
                onQuote={(markdown, title) => setDialog({ kind: 'quote', markdown, title })}
                onCompanion={() => setCompanion((x) => !x)}
                aside={
                  companion && wide ? (
                    <div className="h-full">
                      <CompanionPanel articleId={activeId} subject={companionSubject} pending={ask} onConsumed={() => setAsk(null)} onClose={() => setCompanion(false)} onOpenSettings={() => openPanelSettings('ai')} />
                    </div>
                  ) : null
                }
              />
            ) : (
            <Reader
              key={activeId}
              id={activeId}
              settings={settings}
              onBack={() => setActiveId('')}
              onState={markLocal}
              toolbarExtra={(a, v) => (
                <>
                  {plugins?.toolbar?.(a, v)}
                  {a.audio && (
                    <button
                      type="button"
                      className="ui-icon-btn"
                      title="进入学习：在视频工作台里听，带时间轴文字稿、搜索、AI 章节、双语与制卡"
                      aria-label="进入学习"
                      onClick={async () => {
                        try {
                          const r = await videoApi.study({ article_id: a.id })
                          setKnownVideoIds((m) => ({ ...m, [r.article.id]: true }))
                          loadFeeds()
                          setActiveId(r.article.id)
                        } catch (e: any) {
                          notify('进入学习失败：' + e.message, true)
                        }
                      }}
                    >
                      <GraduationCap className="h-4 w-4" />
                    </button>
                  )}
                  {featureEnabled('notes') && (
                    <button
                      type="button"
                      className="ui-icon-btn"
                      disabled={savingNote}
                      title="存为笔记（当前阅读版本，转成 Markdown）"
                      aria-label="存为笔记"
                      onClick={async () => {
                        setSavingNote(true)
                        try {
                          const n = await rssApi.toNote(a.id, v && !v.missing ? v.version : 'original')
                          notify(`已存为笔记「${n.title}」`)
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
                  {featureEnabled('practice') && (
                    <button
                      type="button"
                      className="ui-icon-btn"
                      title="生成知识卡片（AI 提炼候选）"
                      aria-label="生成知识卡片"
                      onClick={() =>
                        setCardSource({
                          title: articleTitle(a),
                          text: (v?.body || a.body || a.summary || '').replace(/<[^>]+>/g, ' '),
                          id: a.id,
                          url: a.url || '',
                        })
                      }
                    >
                      <Layers className="h-4 w-4" />
                    </button>
                  )}
                  <SlotActionBar
                    slot="rss.article.actions"
                    iconOnly
                    payload={{
                      articleId: a.id,
                      title: articleTitle(a),
                      url: a.url || '',
                      feedTitle: a.feed_title || '',
                      hasBody: Boolean(v?.body || a.body || a.summary),
                    }}
                  />
                  <button type="button" className={`ui-icon-btn ${companion ? 'text-primary' : ''}`} onClick={() => setCompanion((x) => !x)} title="AI 伴读 (a)" aria-label="AI 伴读" aria-pressed={companion}>
                    <Sparkles className="h-4 w-4" />
                  </button>
                </>
              )}
              aside={
                <>
                  {plugins?.aside}
                  <SlotCardHost
                    slot="rss.article.inspector"
                    payload={{ articleId: activeId }}
                    className="w-72 shrink-0 overflow-y-auto border-l border-hairline bg-surface/40 p-3 max-xl:hidden"
                  />
                  {companion && wide && (
                    <div className="h-full">
                      <CompanionPanel articleId={activeId} subject={companionSubject} pending={ask} onConsumed={() => setAsk(null)} onClose={() => setCompanion(false)} onOpenSettings={() => openPanelSettings('ai')} />
                    </div>
                  )}
                </>
              }
              versions={plugins?.versions}
              onBodyReady={(el, a) => {
                articleRef.current = a
                attach(el)
                plugins?.onBodyReady?.(el, a)
              }}
              onOpenAISettings={() => openPanelSettings('ai')}
              onAsk={askAI}
              onDeleted={() => {
                setActiveId('')
                loadList()
                loadFeeds()
              }}
            />
            )
          ) : (
            <ReaderEmpty />
          )}
        </div>
      </div>
      )}
      {toolbar}
      {companion && activeId && !wide && sel.kind !== 'books' && (
        <>
          <div aria-hidden className="fixed inset-0 z-30 bg-black/30" onClick={() => setCompanion(false)} />
          <div className="fixed inset-y-0 right-0 z-40 w-full max-w-[380px] shadow-2xl">
            <CompanionPanel articleId={activeId} subject={companionSubject} pending={ask} onConsumed={() => setAsk(null)} onClose={() => setCompanion(false)} onOpenSettings={() => openPanelSettings('ai')} />
          </div>
        </>
      )}
      {dialog?.kind === 'subscribe' && (
        <SubscribeDialog
          folders={folders}
          onClose={() => setDialog(null)}
          onAdded={() => {
            loadFeeds()
            loadList()
          }}
          onVideoAdded={(aid) => {
            setKnownVideoIds((m) => ({ ...m, [aid]: true }))
            loadFeeds()
            loadList()
            setActiveId(aid)
          }}
        />
      )}
      {dialog?.kind === 'rules' && <RulesDialog feeds={feeds || []} folders={folders} feed={dialog.feed} onClose={() => setDialog(null)} />}
      {dialog?.kind === 'digest' && <DigestDialog folders={folders} initialFolder={sel.kind === 'folder' ? sel.folder : ''} onClose={() => setDialog(null)} />}
      {dialog?.kind === 'failed' && (
        <FailedFeedsDialog
          feeds={(feeds || []).filter((f) => f.last_error)}
          onClose={() => setDialog(null)}
          onChanged={() => {
            loadFeeds()
            loadList()
          }}
        />
      )}
      {dialog?.kind === 'feed' && (
        <FeedDialog
          feed={dialog.feed}
          folders={folders}
          onClose={() => setDialog(null)}
          onChanged={() => {
            loadFeeds()
            loadList()
          }}
          onRemoved={() => {
            if (sel.kind === 'feed' && sel.id === dialog.feed.id) select({ kind: 'unread' })
            loadFeeds()
            loadList()
          }}
        />
      )}
      {dialog?.kind === 'folder' && (
        <FolderDialog
          folder={dialog.folder}
          onClose={() => setDialog(null)}
          onChanged={(to) => {
            if (sel.kind === 'folder' && sel.folder === dialog.folder) select(to ? { kind: 'folder', folder: to } : { kind: 'all' })
            loadFeeds()
          }}
        />
      )}
      {dialog?.kind === 'quote' && <QuoteToNoteDialog markdown={dialog.markdown} newTitle={dialog.title} onClose={() => setDialog(null)} />}
      {pasteVideoOpen && (
        <PasteVideoDialog
          folders={folders}
          initialTab={pasteVideoOpen}
          onClose={() => setPasteVideoOpen(false)}
          onSubscribed={() => {
            loadFeeds()
            loadList()
          }}
          onAdded={(aid) => {
            setKnownVideoIds((m) => ({ ...m, [aid]: true }))
            loadFeeds()
            loadList()
            setActiveId(aid)
          }}
        />
      )}
      {cardSource && (
        <GenerateCardsModal
          open
          onClose={() => setCardSource(null)}
          title={cardSource.title}
          text={cardSource.text}
          sourceKind="rss"
          sourceId={cardSource.id}
          sourceUrl={cardSource.url}
        />
      )}
    </ShellLayout>
  )
}
