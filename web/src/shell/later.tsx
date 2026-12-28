import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Bookmark } from 'lucide-react'
import type { Article } from '@workbench-modules/rss/api'
import {
  useFeatures,
  useLiveEvent,
  useRegisterShellCommands,
  useShellChrome,
  type ShellCommand,
} from '@workbench/shell'

const loadRssApi = () => import('@workbench-modules/rss/api')

export interface ViewLaterApi {
  items: Article[]
  count: number
  loading: boolean
  open: boolean
  setOpen: (open: boolean) => void
  toggleOpen: () => void
  isLater: (articleId: string) => boolean
  setLater: (articleId: string, later: boolean, opts?: { silent?: boolean; label?: string }) => Promise<void>
  toggleLater: (articleId: string, label?: string) => Promise<void>
  refresh: () => Promise<void>
}

const ViewLaterContext = createContext<ViewLaterApi | null>(null)

export function useViewLater(): ViewLaterApi {
  const ctx = useContext(ViewLaterContext)
  if (!ctx) throw new Error('useViewLater must be used inside <ViewLaterProvider>')
  return ctx
}

/**
 * Shell-level unified "稍后查看" (Watch / Listen / Read Later) store.
 * Backed by the synced RSS `later` flag and refreshed live on `rss:changed` SSE events
 * (including multi-device sync pulls).
 */
export function ViewLaterProvider({ children }: { children: ReactNode }) {
  const { notify } = useShellChrome()
  const { enabled } = useFeatures()
  const rssEnabled = enabled('rss')

  const [items, setItems] = useState<Article[]>([])
  const [loading, setLoading] = useState(false)
  const [open, setOpen] = useState(false)
  const [optimistic, setOptimistic] = useState<Record<string, boolean>>({})
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  const refresh = useCallback(async () => {
    if (!rssEnabled) {
      setItems([])
      return
    }
    setLoading(true)
    try {
      const { rssApi } = await loadRssApi()
      const r = await rssApi.later()
      if (!mountedRef.current) return
      setItems(r.items || [])
      setOptimistic({})
    } catch {
      // keep existing items on transient network failure
    } finally {
      if (mountedRef.current) setLoading(false)
    }
  }, [rssEnabled])

  useEffect(() => {
    void refresh()
  }, [refresh])

  // Refresh automatically whenever local edits or multi-device sync emit rss.changed.
  useLiveEvent((m) => {
    if ((m.type === 'rss.changed' || m.type === 'reset') && rssEnabled) {
      void refresh()
    }
  })

  const idSet = useMemo(() => {
    const s = new Set<string>()
    for (const it of items) s.add(it.id)
    for (const [id, val] of Object.entries(optimistic)) {
      if (val) s.add(id)
      else s.delete(id)
    }
    return s
  }, [items, optimistic])

  const isLater = useCallback((articleId: string) => idSet.has(articleId), [idSet])

  const setLater = useCallback(
    async (articleId: string, later: boolean, opts?: { silent?: boolean; label?: string }) => {
      if (!articleId) return
      let removed: Article | undefined
      setOptimistic((prev) => ({ ...prev, [articleId]: later }))
      if (!later) {
        setItems((prev) => {
          removed = prev.find((x) => x.id === articleId)
          return prev.filter((x) => x.id !== articleId)
        })
      }
      try {
        const { rssApi } = await loadRssApi()
        await rssApi.setState(articleId, { later })
        if (!opts?.silent) {
          const kindLabel = opts?.label || '稍后查看'
          notify(later ? `已加入${kindLabel}` : `已移出稍后查看`)
        }
        await refresh()
      } catch (e: unknown) {
        setOptimistic((prev) => {
          const next = { ...prev }
          delete next[articleId]
          return next
        })
        if (!later && removed) {
          const restored = removed
          setItems((prev) => (prev.some((x) => x.id === restored.id) ? prev : [restored, ...prev]))
        }
        notify(e instanceof Error ? `操作失败：${e.message}` : '操作失败', true)
      }
    },
    [notify, refresh],
  )

  const toggleLater = useCallback(
    async (articleId: string, label?: string) => {
      const next = !idSet.has(articleId)
      await setLater(articleId, next, { label })
    },
    [idSet, setLater],
  )

  const toggleOpen = useCallback(() => setOpen((v) => !v), [])

  const commands = useMemo<ShellCommand[]>(() => {
    if (!rssEnabled) return []
    return [
      {
        id: 'view-later.open',
        category: '稍后查看',
        title: '打开稍后查看列表',
        sub: `包含稍后播放的视频/播客与稍后阅读的文章（当前 ${idSet.size} 项）`,
        keywords: ['later', 'watch', 'read', 'queue', 'shaohou', '稍后查看', '稍后播放', '稍后阅读', '待看'],
        icon: Bookmark,
        module: 'rss',
        run: () => setOpen(true),
      },
    ]
  }, [rssEnabled, idSet.size])

  useRegisterShellCommands('view-later', commands)

  const value = useMemo<ViewLaterApi>(
    () => ({
      items,
      count: idSet.size,
      loading,
      open,
      setOpen,
      toggleOpen,
      isLater,
      setLater,
      toggleLater,
      refresh,
    }),
    [items, idSet.size, loading, open, toggleOpen, isLater, setLater, toggleLater, refresh],
  )

  return <ViewLaterContext.Provider value={value}>{children}</ViewLaterContext.Provider>
}
