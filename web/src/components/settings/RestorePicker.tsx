/** 局部恢复选择器。用户主动进入才读取标题，搜索与翻页由服务端执行，关闭后清除当前页和未完成请求。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { Notice } from '@workbench/ui'
import { api } from '../../api'
import type { RestoreReview } from '../../shell/restoreReview'

/** 每页只接收选择引用、可读名称及可选的父项名称，引用本身没有写入权限。 */
interface OptionPage {
  items: { ref: string; label: string; parent?: string }[]
  more: boolean
}

/** 来源固定在打开弹窗时的请求。回调仅切换到局部预览，用户需要另行确认写入。 */
interface PickerProps {
  source: string
  local: boolean
  onReview: (next: RestoreReview) => void
}

/** 接收来源、是否本机和报告回调（PickerProps），返回分页选择器。读取失败可重试，不自动发起正式恢复。 */
export function RestorePicker({ source, local, onReview }: PickerProps) {
  const [search, setSearch] = useState('')
  const [query, setQuery] = useState('')
  const [offset, setOffset] = useState(0)
  const [page, setPage] = useState<OptionPage>()
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const request = useRef<AbortController | null>(null)

  /** read 按可选 choice（选择引用）读取一页或该目标的差异，返回异步完成信号。取消后不能切换报告或覆盖新页。 */
  const read = useCallback(async (choice?: string) => {
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    setLoading(true)
    setError('')
    if (!choice) setPage(undefined)
    try {
      const body = JSON.stringify({ ...JSON.parse(source), local, choice, query, offset })
      const init = { method: 'POST', body, signal: controller.signal, timeoutMs: 185000 }
      if (choice) {
        const result = await api<RestoreReview>('/api/sync/restore/selection/preview', init)
        if (!controller.signal.aborted) onReview({ ...result, choice, local })
      } else {
        const result = await api<OptionPage>('/api/sync/restore/selection/options', init)
        if (!controller.signal.aborted) setPage(result)
      }
    } catch (cause) {
      if (!controller.signal.aborted) setError(cause instanceof Error ? cause.message : '读取备份失败，请重试')
    } finally {
      if (!controller.signal.aborted) setLoading(false)
    }
  }, [source, local, query, offset, onReview])

  /** 按已提交的搜索词和页码读取。输入每个字符时不重新下载整份远端备份。清理函数中止旧请求，无返回值。 */
  useEffect(() => {
    void read()
    return () => request.current?.abort()
  }, [read])

  return (
    <div className="space-y-3 text-sm">
      <p className="text-xs leading-relaxed text-muted">选择一项后先核对差异。任务缺少的所属项目或里程碑会一并列出，已有父项保持原样。</p>
      <form className="flex items-center gap-2" onSubmit={event => {
        event.preventDefault()
        if (loading) return
        if (query === search.trim() && offset === 0) void read()
        setQuery(search.trim())
        setOffset(0)
      }}>
        <input autoFocus type="search" className="ui-input min-w-0 flex-1" aria-label="搜索备份中的记录"
          placeholder="项目、任务编号、任务或里程碑名称" maxLength={120}
          value={search} onChange={event => setSearch(event.target.value)} />
        <button type="submit" className="ui-btn" disabled={loading}>搜索</button>
      </form>
      {error && <Notice tone="error">{error}</Notice>}
      {loading && <p role="status" className="text-muted">正在读取备份…</p>}
      {!page && !loading && error && <button type="button" className="ui-btn" onClick={() => void read()}>重新读取</button>}
      {page && (page.items.length === 0 ? <p role="status" className="py-4 text-muted">未找到可恢复的记录</p> : <>
        <ul className="max-h-[42vh] divide-y divide-current/10 overflow-y-auto rounded-lg border border-current/10">
          {page.items.map(item => <li key={item.ref}>
            <button type="button" disabled={loading} onClick={() => void read(item.ref)}
              className="flex w-full items-center justify-between gap-3 p-3 text-left hover:bg-black/[.04] dark:hover:bg-white/[.05]">
              <span className="min-w-0 break-words">
                <span className="block font-medium">{item.label}</span>
                {item.parent && <span className="mt-1 block text-xs text-muted">{item.parent}</span>}
              </span>
              <span className="shrink-0 text-xs text-muted">核对差异</span>
            </button>
          </li>)}
        </ul>
        <div className="flex items-center justify-between gap-2">
          <button type="button" className="ui-btn" disabled={loading || !offset} onClick={() => setOffset(Math.max(0, offset - 30))}>上一页</button>
          <span className="text-xs text-muted" aria-live="polite">第 {offset + 1}–{offset + page.items.length} 条</span>
          <button type="button" className="ui-btn" disabled={loading || !page.more} onClick={() => setOffset(offset + page.items.length)}>下一页</button>
        </div>
      </>)}
    </div>
  )
}
