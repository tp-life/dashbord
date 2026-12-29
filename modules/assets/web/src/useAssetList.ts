import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { assetsApi, type AssetFilterParams, type AssetView, type BrowseResult } from './api'

const PAGE = 120
/** Largest page the server returns (store.AssetPageMax). */
const REFRESH_PAGE = 500
const REFRESH_DELAY = 100

export type AssetListQuery = Omit<AssetFilterParams, 'limit' | 'offset'>

interface Loaded {
  /** The query these items answer, as JSON. */
  key: string
  items: AssetView[]
  total: number
}

export interface AssetList {
  /** Identifies the query on screen; changes whenever the user looks at something else. */
  key: string
  items: AssetView[]
  total: number
  /** The first page of a new query is on its way; items still show the previous one. */
  loading: boolean
  loadingMore: boolean
  hasMore: boolean
  error: string
  moreError: string
  /** Goes up with every refresh, for data shown next to the list. */
  revision: number
  loadMore: () => void
  /** Reloads what is already loaded without a spinner, keeping the scroll position. */
  refresh: () => void
  patchItem: (id: string, patch: Partial<AssetView>) => void
  /** Shows a new order at once; the next refresh confirms it. */
  reorder: (items: AssetView[]) => void
}

const message = (e: unknown) => (e instanceof Error ? e.message : String(e))

function uniqueById(items: AssetView[]): AssetView[] {
  const seen = new Set<string>()
  return items.filter((it) => !seen.has(it.id) && seen.add(it.id))
}

/** A paged asset list. A null query pauses it and keeps what was loaded. */
export function useAssetList(query: AssetListQuery | null, opts?: { refreshOnResume?: boolean }): AssetList {
  const refreshOnResume = opts?.refreshOnResume !== false
  const key = query ? JSON.stringify(query) : ''
  const [list, setList] = useState<Loaded>({ key: '', items: [], total: 0 })
  const [error, setError] = useState('')
  const [moreError, setMoreError] = useState('')
  const [loadingMore, setLoadingMore] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const [revision, setRevision] = useState(0)

  // Requests finish in any order: they compare against these instead of what was on screen when they started.
  const wanted = useRef(key)
  wanted.current = key
  const loaded = useRef(list)
  const commit = useCallback((next: Loaded) => {
    loaded.current = next
    setList(next)
  }, [])

  const refreshing = useRef(false)
  const refreshAgain = useRef(false)
  const refresh = useCallback(() => {
    if (refreshing.current) {
      refreshAgain.current = true
      return
    }
    refreshing.current = true
    window.setTimeout(async () => {
      refreshAgain.current = false
      const start = loaded.current
      try {
        if (!wanted.current) return
        if (start.key !== wanted.current) {
          setAttempt((n) => n + 1) // the first page is still loading and may predate this change
          return
        }
        const params = JSON.parse(start.key) as AssetListQuery
        const want = Math.max(PAGE, start.items.length)
        const fresh: AssetView[] = []
        let total = 0
        do {
          const res = await assetsApi.listItems({ ...params, limit: Math.min(REFRESH_PAGE, want - fresh.length), offset: fresh.length })
          total = res.total
          if (res.items.length === 0) break
          fresh.push(...res.items)
        } while (fresh.length < Math.min(want, total))
        const now = loaded.current
        if (now.key !== start.key) return
        // Keep a page that arrived while this was running.
        commit({ key: start.key, items: uniqueById([...fresh, ...now.items.slice(start.items.length)]), total })
      } catch {
        // What is on screen stays usable; the next change or view switch tries again.
      } finally {
        setRevision((n) => n + 1)
        refreshing.current = false
        if (refreshAgain.current) refresh()
      }
    }, REFRESH_DELAY)
  }, [commit])

  useEffect(() => {
    if (!key) return
    setMoreError('')
    setError('')
    if (loaded.current.key === key) {
      if (refreshOnResume) refresh() // back to a list that is still here
      return
    }
    let stale = false
    assetsApi
      .listItems({ ...(JSON.parse(key) as AssetListQuery), limit: PAGE })
      .then((res) => !stale && commit({ key, items: res.items, total: res.total }))
      .catch((e) => !stale && setError(message(e)))
    return () => {
      stale = true
    }
  }, [key, attempt, commit, refresh, refreshOnResume])

  const fetchingMore = useRef(false)
  const loadMore = useCallback(async () => {
    const start = loaded.current
    if (fetchingMore.current || !start.key || start.key !== wanted.current || start.items.length >= start.total) return
    fetchingMore.current = true
    setLoadingMore(true)
    setMoreError('')
    try {
      const res = await assetsApi.listItems({ ...(JSON.parse(start.key) as AssetListQuery), limit: PAGE, offset: start.items.length })
      const now = loaded.current
      // The list changed underneath: this offset no longer fits, and the sentinel will ask again.
      if (now.key !== start.key || now.items.length !== start.items.length) return
      const items = uniqueById([...now.items, ...res.items])
      commit({ key: now.key, items, total: res.total })
      if (res.items.length === 0 || items.length < now.items.length + res.items.length) refresh()
    } catch (e) {
      if (loaded.current.key === start.key) setMoreError(message(e))
    } finally {
      fetchingMore.current = false
      setLoadingMore(false)
    }
  }, [commit, refresh])

  const patchItem = useCallback(
    (id: string, patch: Partial<AssetView>) => {
      const now = loaded.current
      commit({ ...now, items: now.items.map((it) => (it.id === id ? { ...it, ...patch } : it)) })
    },
    [commit],
  )

  return {
    key,
    items: list.items,
    total: list.total,
    loading: key !== '' && list.key !== key && !error,
    loadingMore,
    hasMore: list.key === key && list.items.length < list.total,
    error,
    moreError,
    revision,
    loadMore: useCallback(() => void loadMore(), [loadMore]),
    refresh,
    patchItem,
    reorder: useCallback((items) => commit({ ...loaded.current, items }), [commit]),
  }
}

/** Subfolders of one storage folder; pass an empty source to pause. */
export function useAssetFolders(sourceId: string, prefix: string, revision: number): BrowseResult['folders'] {
  const at = `${sourceId}\n${prefix}`
  const [state, setState] = useState<{ at: string; folders: BrowseResult['folders'] }>({ at: '', folders: [] })
  useEffect(() => {
    if (!sourceId) return
    let stale = false
    assetsApi
      .browseSource(sourceId, prefix)
      .then((res) => !stale && setState({ at, folders: res.folders }))
      .catch(() => {}) // the file list of the same folder reports the error
    return () => {
      stale = true
    }
  }, [sourceId, prefix, at, revision])
  return sourceId && state.at === at ? state.folders : NO_FOLDERS
}
const NO_FOLDERS: BrowseResult['folders'] = []

export interface AssetSelection {
  ids: string[]
  has: (id: string) => boolean
  /** range: select everything between the last clicked item and this one. */
  toggle: (id: string, range?: boolean) => void
  selectAll: () => void
  clear: () => void
}

/**
 * Multi-selection over the loaded items. It only ever contains items on screen: changing the view or
 * a filter (scope) drops it, and items that leave the list leave the selection.
 */
export function useAssetSelection(items: AssetView[], scope: string): AssetSelection {
  const [picked, setPicked] = useState<{ scope: string; ids: Set<string> }>({ scope, ids: new Set() })
  const anchor = useRef({ scope, id: '' })
  const ids = useMemo(
    () => (picked.scope === scope ? items.filter((it) => picked.ids.has(it.id)).map((it) => it.id) : []),
    [items, picked, scope],
  )
  const set = useMemo(() => new Set(ids), [ids])

  const toggle = (id: string, range = false) => {
    const next = new Set(set)
    const from = range && anchor.current.scope === scope ? items.findIndex((it) => it.id === anchor.current.id) : -1
    const to = items.findIndex((it) => it.id === id)
    if (from >= 0 && to >= 0) {
      for (const it of items.slice(Math.min(from, to), Math.max(from, to) + 1)) next.add(it.id)
    } else if (!next.delete(id)) {
      next.add(id)
    }
    anchor.current = { scope, id }
    setPicked({ scope, ids: next })
  }

  return {
    ids,
    has: (id) => set.has(id),
    toggle,
    selectAll: () => setPicked({ scope, ids: new Set(items.map((it) => it.id)) }),
    clear: () => setPicked({ scope, ids: new Set() }),
  }
}
