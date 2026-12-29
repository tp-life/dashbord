/** 分页目录控制器。所有页和游标仅驻留在内存，由 notes.changed 失效，不同步或备份。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { notesApi, queryApi, type Note, type NoteTreePage } from './api'
import type { TagCount } from './tags'

/** 合并两组元数据，保留稳定 ID 和第一组顺序。并发新建导致页边界重复时只显示一次，不抛出错误。 */
export function mergeMetadata(previous: Note[] | null, incoming: Note[]): Note[] {
  return [...new Map([...(previous || []), ...incoming].map((note) => [note.id, note])).values()]
}

/**
 * 管理当前模块 active、目标页签 ids（逗号分隔）和侧栏子页。返回已加载树、分页控制器和刷新函数。
 * 目录不可用时交给现有离线列表恢复。每轮刷新取消旧请求，过期响应不能覆盖较新的同步结果。
 */
export function useNoteDirectory(active: boolean, ids: string) {
  const [notes, setNotes] = useState<Note[] | null>(null)
  const [counts, setCounts] = useState<Record<string, number>>({})
  const [pages, setPages] = useState<Record<string, string>>({})
  const [facets, setFacets] = useState<TagCount[] | null>(null)
  const [offline, setOffline] = useState(false)
  const [version, setVersion] = useState(0)
  const [errors, setErrors] = useState<Record<string, boolean>>({})
  const generation = useRef(new AbortController())
  const loading = useRef(new Set<string>())

  /** 收取 page 数据，parent 缺省表示页签路径。无返回值，失败由请求发起方处理。 */
  const accept = useCallback((page: NoteTreePage, parent?: string) => {
    setNotes((old) => mergeMetadata(old, page.items))
    setCounts((old) => ({ ...old, ...page.child_counts }))
    if (parent !== undefined) setPages((old) => ({ ...old, [parent]: page.next_cursor || '' }))
  }, [])

  /** 加载 parent 目录的指定 offset。相同层的重复请求合并，出错时展示重试行，不自动无限重试。 */
  const fetchPage = useCallback(async (parent: string, offset = '0') => {
    const { signal } = generation.current
    const running = loading.current
    if (signal.aborted || running.has(parent)) return
    running.add(parent)
    try {
      const page = await queryApi.treePage({ parent_id: parent, offset, limit: '100' }, signal)
      if (!signal.aborted) {
        if (!parent && offset === '0') setNotes(page.items)
        accept(page, parent)
        setErrors((old) => ({ ...old, [parent]: false }))
      }
    } catch {
      if (signal.aborted) return
      if (!parent && offset === '0') {
        try {
          const fallback = await notesApi.list()
          if (!signal.aborted) { setOffline(true); setNotes(fallback) }
          return
        } catch { /* 两个来源均失败时保留可重试入口。 */ }
      }
      if (!signal.aborted) {
        setErrors((old) => ({ ...old, [parent]: true }))
        setNotes((old) => old || [])
      }
    } finally { running.delete(parent) }
  }, [accept])

  /** 创建一轮全新的分页快照。无参数，返回首层加载完成的 Promise，标签计数异步补齐。 */
  const refresh = useCallback(async () => {
    generation.current.abort()
    generation.current = new AbortController()
    loading.current = new Set()
    const { signal } = generation.current
    setOffline(false)
    setCounts({})
    setPages({})
    setErrors({})
    // 同步刷新期间保留上次快照，避免用户点击的目录行在网络往返期间消失。
    // 收到首层后整体替换，后续分页和页签路径再增量合并。
    await fetchPage('')
    if (!signal.aborted) setVersion((value) => value + 1)
    if (!signal.aborted) queryApi.facets(signal).then((values) => { if (!signal.aborted) setFacets(values) }, () => setFacets(null))
  }, [fetchPage])

  useEffect(() => {
    if (!active) return
    return () => generation.current.abort()
  }, [active])

  useEffect(() => {
    if (!active || !ids || offline) return
    const controller = new AbortController()
    queryApi.treePage({ ids, limit: '500' }, controller.signal).then((page) => {
      if (!controller.signal.aborted) accept(page)
    }, () => {})
    return () => controller.abort()
  }, [active, ids, offline, version, accept])

  // 页底的子页面列表与树共用首批数据。即便来自搜索深链、侧栏收起，也应能看见当前页的直接子项。
  const current = ids.split(',')[0]
  useEffect(() => {
    if (active && current && !offline && counts[current] && pages[current] === undefined && !errors[current]) {
      void fetchPage(current)
    }
  }, [active, current, offline, counts, pages, errors, fetchPage])

  return { notes, setNotes, pages, counts, errors, facets, offline, version, refresh, fetchPage }
}

export type NoteDirectory = ReturnType<typeof useNoteDirectory>
