import { useEffect, useRef, type RefObject } from 'react'
import { Loader2 } from 'lucide-react'
import type { AssetList } from './useAssetList'

/** Foot of a paged list: fetches the next page before the user gets there. */
export function LoadMore({ list, root }: { list: AssetList; root: RefObject<HTMLElement | null> }) {
  const ref = useRef<HTMLDivElement | null>(null)
  const { hasMore, loading, loadingMore, moreError, loadMore, items, total } = list

  // Observing again after every page also covers a page too short to push this out of view.
  useEffect(() => {
    const el = ref.current
    if (!el || !hasMore || loading || loadingMore || moreError) return
    const io = new IntersectionObserver((e) => e[0].isIntersecting && loadMore(), { root: root.current, rootMargin: '600px' })
    io.observe(el)
    return () => io.disconnect()
  }, [hasMore, loading, loadingMore, moreError, loadMore, items.length, root])

  if (!hasMore) return null
  return (
    <div ref={ref} className="flex items-center justify-center gap-2 py-3 text-xs text-muted">
      {moreError ? (
        <>
          <span className="text-rose-500">加载更多失败：{moreError}</span>
          <button type="button" className="ui-btn text-xs" onClick={loadMore}>
            重试
          </button>
        </>
      ) : (
        <>
          <Loader2 className="h-3.5 w-3.5 animate-spin" /> 已加载 {items.length} / {total} 项
        </>
      )}
    </div>
  )
}
