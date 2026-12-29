import { Loader2, SearchX } from 'lucide-react'
import { useCallback, useEffect, useState } from 'react'
import { EmptyState } from '@workbench/ui'
import { openLink, useLiveEvent } from './runtime'
import { scheduleApi, todoApi, v2Api, type Occurrence, type ScheduleTodo, type UnifiedSearchHit } from './api'

const TYPE_LABEL: Record<string, string> = {
  event: '日程',
  todo: '待办',
  subtask: '子任务',
  goal: '目标',
  time_block: '时间块',
  project_task: '项目任务',
}

/** 统一游标分页搜索结果（Q45 / A13：突破 30 条上限，支持按类型筛选并显式标注不可用来源）。 */
export function SearchResults({
  q,
  onOpenEvent,
  onOpenTodo,
}: {
  q: string
  onOpenEvent: (o: Occurrence) => void
  onOpenTodo: (t: ScheduleTodo) => void
}) {
  const [typeFilter, setTypeFilter] = useState('')
  const [items, setItems] = useState<UnifiedSearchHit[] | null>(null)
  const [total, setTotal] = useState(0)
  const [nextCursor, setNextCursor] = useState('')
  const [hasMore, setHasMore] = useState(false)
  const [unavailable, setUnavailable] = useState<string[]>([])
  const [loadingMore, setLoadingMore] = useState(false)
  const [err, setErr] = useState('')

  const load = useCallback(
    async (cursor = '', append = false, signal?: AbortSignal) => {
      try {
        const res = await v2Api.unifiedSearch({ q, types: typeFilter || undefined, cursor: cursor || undefined, limit: 30 }, signal)
        setItems((prev) => (append && prev ? [...prev, ...(res.items || [])] : res.items || []))
        setTotal(res.total || 0)
        setNextCursor(res.next_cursor || '')
        setHasMore(!!res.has_more)
        setUnavailable(res.unavailable_sources || [])
        setErr('')
      } catch (e: any) {
        if (!signal?.aborted) setErr(e.message || '搜索失败')
      }
    },
    [q, typeFilter],
  )

  useEffect(() => {
    const ctrl = new AbortController()
    const t = setTimeout(() => void load('', false, ctrl.signal), 180)
    return () => {
      clearTimeout(t)
      ctrl.abort()
    }
  }, [load])

  useLiveEvent((m) => {
    if (m.type === 'schedule.changed' || m.type === 'todos.changed') void load('', false)
  })

  const openHit = async (hit: UnifiedSearchHit) => {
    if (hit.type === 'event') {
      try {
        const ev = await scheduleApi.get(hit.id)
        onOpenEvent({ ...ev, start: ev.start_at, end: ev.end_at })
      } catch {
        // ignore
      }
    } else if (hit.type === 'todo' || hit.type === 'subtask') {
      const targetId = hit.type === 'subtask' && hit.parent_id ? hit.parent_id : hit.id
      try {
        const td = await todoApi.get(targetId)
        onOpenTodo(td)
      } catch {
        // ignore
      }
    } else if (hit.type === 'project_task' && hit.project_id) {
      openLink({ module: 'projects', tab: hit.project_id, ref: 'tab:plan' })
    } else if (hit.type === 'goal') {
      openLink({ module: 'schedule', tab: 'goals', ref: hit.id })
    } else if (hit.type === 'time_block' && hit.parent_id) {
      try {
        const td = await todoApi.get(hit.parent_id)
        onOpenTodo(td)
      } catch {
        // ignore
      }
    }
  }

  const loadMore = async () => {
    if (!hasMore || loadingMore) return
    setLoadingMore(true)
    try {
      await load(nextCursor, true)
    } finally {
      setLoadingMore(false)
    }
  }

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5">
          {['', 'event', 'todo', 'subtask', 'goal', 'time_block', 'project_task'].map((tp) => (
            <button
              key={tp || 'all'}
              type="button"
              onClick={() => setTypeFilter(tp)}
              className={`rounded-full px-2.5 py-1 text-[12px] transition-colors ${
                typeFilter === tp ? 'bg-primary text-white font-medium' : 'bg-surface-strong/70 text-body hover:bg-surface-strong'
              }`}
            >
              {tp ? TYPE_LABEL[tp] : '全部类型'}
            </button>
          ))}
        </div>
        <span className="font-mono text-[12px] tabular-nums text-muted">共 {total} 条匹配</span>
      </div>

      {unavailable.length > 0 && (
        <div className="rounded-lg border border-hairline bg-surface-subtle/60 px-3 py-1.5 text-[12px] text-muted">
          暂不可用的外部来源：{unavailable.join('、')}（不影响日程内搜索）
        </div>
      )}

      {err ? (
        <div className="ui-card p-5 text-[13px] text-tone-error">搜索失败：{err}</div>
      ) : items === null ? (
        <div className="ui-card p-5 text-[13px] text-muted">正在搜索…</div>
      ) : items.length === 0 ? (
        <EmptyState icon={SearchX} title="没有匹配的日程、待办或目标" description="支持搜索日程、待办、子任务、目标、执行时间块与已授权项目任务。" />
      ) : (
        <section className="ui-card divide-y divide-hairline-soft p-1.5">
          {items.map((hit) => (
            <button
              key={`${hit.type}:${hit.id}`}
              type="button"
              onClick={() => void openHit(hit)}
              className="flex w-full items-center gap-3 rounded-lg px-2.5 py-2 text-left hover:bg-surface"
            >
              <span className="w-16 shrink-0 rounded bg-surface-strong px-1.5 py-0.5 text-center text-[11px] font-medium text-muted">
                {TYPE_LABEL[hit.type] || hit.type}
              </span>
              <div className="min-w-0 flex-1">
                <div className={`truncate text-[13.5px] ${hit.status === 'done' ? 'text-muted line-through' : 'text-ink'}`}>{hit.title}</div>
                {hit.snippet && <div className="truncate text-[11.5px] text-muted">{hit.snippet}</div>}
              </div>
              {hit.project_name && <span className="shrink-0 rounded bg-primary-soft/60 px-1.5 py-0.5 text-[11px] text-primary">{hit.project_name}</span>}
              {hit.date && <span className="shrink-0 font-mono text-[12px] tabular-nums text-muted">{hit.date}</span>}
            </button>
          ))}
          {hasMore && (
            <div className="flex justify-center p-2">
              <button type="button" onClick={() => void loadMore()} disabled={loadingMore} className="ui-btn ui-btn-sm">
                {loadingMore && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                加载更多（剩余 {Math.max(total - items.length, 0)} 条）
              </button>
            </div>
          )}
        </section>
      )}
    </div>
  )
}
