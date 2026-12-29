/** 同步设置页中的本机恢复入口。只在用户展开后请求可恢复的模块清单，不在浏览器保存副本内容。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import type { SettingsPaneProps } from '@workbench/shell'
import { Notice } from '@workbench/ui'
import { api } from '../../api'
import { restoreCancelled, restoreCatalogChanged, restoreIncomplete, reviewedShellApi } from '../../shell/restoreReview'

/** id 是本机随机编号，无目录信息。pending 指向该模块第一次恢复中断前的现场。 */
interface LocalEntry {
  id: string
  created_at: string
  module: string
  title: string
  count: number
  pending: boolean
}

/** 分页仅返回通过文件认证且模块有恢复能力的条目。不可读取的文件单独计数。 */
interface Catalog {
  available: boolean
  paused: boolean
  entries: LocalEntry[]
  next?: string
  invalid: number
}

/** 接收 open（设置页可见性）与 onNotify（通知回调），返回安全副本清单或空值。读取和恢复失败均保留重试入口。 */
export function LocalRestoreCard({ open, onNotify }: Pick<SettingsPaneProps, 'open' | 'onNotify'>) {
  const [catalog, setCatalog] = useState<Catalog>()
  const [expanded, setExpanded] = useState(false)
  const [busy, setBusy] = useState(false)
  const [loading, setLoading] = useState(false)
  const [failure, setFailure] = useState('')
  const [progress, setProgress] = useState('')
  const request = useRef<AbortController | null>(null)

  /** load 接收 after（上一页末尾的随机编号，可省略），返回异步完成信号。刷新时取消旧读取，避免迟到的清单覆盖新的暂停状态。 */
  const load = useCallback(async (after?: string) => {
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    setLoading(true)
    setFailure('')
    try {
      const query = expanded ? '?list=1&after=' + encodeURIComponent(after ?? '') : ''
      const page = await api<Catalog>('/api/sync/restore/local' + query, { signal: controller.signal })
      if (controller.signal.aborted) return
      setCatalog(prev => after && prev
        ? { ...page, entries: [...prev.entries, ...page.entries], invalid: prev.invalid + page.invalid }
        : page)
    } catch (error) {
      if (!controller.signal.aborted) setFailure(error instanceof Error ? error.message : '无法读取本机安全副本')
    } finally {
      if (!controller.signal.aborted) setLoading(false)
    }
  }, [expanded])

  /** 仅在设置页打开期间记录最近一次中断的范围。页面关闭后清除，不写入同步偏好。 */
  useEffect(() => {
    if (!open) {
      setProgress('')
      return
    }
    /** 接收 event（宿主进度事件），仅展示字符串报告，无返回值。忽略格式错误和无内容的事件。 */
    const showProgress = (event: Event) => {
      if (event instanceof CustomEvent && typeof event.detail === 'string' && event.detail) setProgress(event.detail)
    }
    window.addEventListener(restoreIncomplete, showProgress)
    return () => window.removeEventListener(restoreIncomplete, showProgress)
  }, [open])

  useEffect(() => {
    if (!open) {
      setCatalog(undefined)
      setExpanded(false)
      return
    }
    // 恢复请求即使失败也可能留下新副本。仅响应恢复结束事件，普通同步刷新不会反复解密文件。
    /** 无参数、无返回值。读取错误由 load 展示，刷新不会清除用户还未核对的中断记录。 */
    const refresh = () => { void load() }
    refresh()
    window.addEventListener(restoreCatalogChanged, refresh)
    return () => {
      window.removeEventListener(restoreCatalogChanged, refresh)
      request.current?.abort()
    }
  }, [open, load])

  /** restore 接收 entry（已选副本条目），返回异步完成信号。通过统一差异弹窗确认，取消与服务端拒绝分别提示，无自动重试。 */
  const restore = async (entry: LocalEntry) => {
    setBusy(true)
    try {
      await reviewedShellApi('/api/sync/restore/local/apply', {
        method: 'POST', body: JSON.stringify({ key: entry.id, module: entry.module }),
      })
      onNotify('已从本机副本恢复所选内容，已保留本机独有项')
    } catch (error) {
      const msg = error instanceof Error ? error.message : '本机副本恢复失败'
      onNotify(msg, msg !== restoreCancelled)
    } finally {
      setBusy(false)
    }
  }

  if (!open || (!catalog?.available && !catalog?.paused && !failure && !progress)) return null
  return (
    <section className="space-y-3 rounded-xl border border-current/10 p-4 text-sm">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-semibold text-ink">本机安全副本</h3>
        <button type="button" className="ui-btn" aria-expanded={expanded} disabled={busy}
          onClick={() => setExpanded(v => !v)}>{expanded ? '收起' : '查看副本'}</button>
      </div>
      {progress && <div role="alert" className="space-y-2">
        <Notice tone="warn">上次中断记录。{progress}</Notice>
        <button type="button" className="ui-btn" onClick={() => setProgress('')}>已核对，关闭此报告</button>
      </div>}
      {catalog?.paused && <Notice tone="error">项目恢复未完成，项目同步已暂停。请重新核对原备份，或选择中断前的本机副本恢复。</Notice>}
      {failure && <div className="flex flex-wrap items-center gap-2">
        <Notice tone="error">{failure}</Notice>
        <button type="button" className="ui-btn" disabled={loading || busy} onClick={() => void load()}>重新读取</button>
      </div>}
      {expanded && <>
        <p className="text-xs leading-relaxed text-muted">副本由当前设备加密保存。恢复时会先保护现有数据，保留仅本机存在的记录。已确认的修改会按同步设置传到其他设备。</p>
        {!!catalog?.invalid && <Notice tone="warn">有 {catalog.invalid} 份文件无法核实，请检查原机密钥和副本完整性。</Notice>}
        {!!catalog?.entries.length && <ul className="divide-y divide-current/10">
          {catalog.entries.map(item => <li key={item.id + '/' + item.module} className="flex flex-wrap items-center justify-between gap-2 py-2">
            <div>
              <div className="font-medium">{item.title || item.module} · {item.count} 条
                {item.pending && <span className="ml-2 text-xs text-tone-warn">首次中断前</span>}
              </div>
              <time className="text-xs text-muted" dateTime={item.created_at}>{new Date(item.created_at).toLocaleString()}</time>
            </div>
            <button type="button" className="ui-btn" disabled={busy || loading || !!failure} onClick={() => void restore(item)}>核对差异</button>
          </li>)}
        </ul>}
        {loading && <p role="status" className="text-xs text-muted">正在核对本机文件…</p>}
        {!loading && !failure && !catalog?.entries.length && <p className="text-xs text-muted">当前没有可恢复的项目副本。</p>}
        {catalog?.next && <button type="button" className="ui-btn" disabled={loading || busy}
          onClick={() => void load(catalog.next)}>加载更早的副本</button>}
      </>}
    </section>
  )
}
