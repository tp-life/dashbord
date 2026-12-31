/** 项目看板的回收站。按用户展开的范围拉取摘要，恢复前再次提交原批次和行版本。 */
import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { Loader2, RotateCcw, Trash2 } from 'lucide-react'
import { useResourceWindow } from './useResourceVisibility'
import { RecycleRow } from './RecycleRow'
import { recycleWarning } from './recycleReceipt'
import { Dialog, Notice, useLiveEvent, useShell } from './runtime'
import { planApi, type RecycledPlanItem } from './api'

/** 接收 projectId（项目标识）及 onChanged（刷新看板回调），返回回收站入口。未打开时不加载隐藏内容。 */
export function PlanRecycle({ projectId, onChanged }: { projectId: string; onChanged: () => void }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button className="ui-btn h-9 shrink-0" type="button" onClick={() => setOpen(true)}>
        <Trash2 className="h-3.5 w-3.5" /> 回收站
      </button>
      {open && <RecycleDialog key={projectId} projectId={projectId} onChanged={onChanged} onClose={() => setOpen(false)} />}
    </>
  )
}

/** 根据项目标识和刷新、关闭回调渲染可分页的任务与里程碑列表。加载错误保留已展示内容，恢复冲突提示重读。 */
function RecycleDialog({ projectId, onChanged, onClose }: { projectId: string; onChanged: () => void; onClose: () => void }) {
  const { notify } = useShell()
  const [items, setItems] = useState<RecycledPlanItem[]>([])
  const [more, setMore] = useState(false)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [saving, setSaving] = useState('')
  const [cleaning, setCleaning] = useState(false)
  const { visibility, isCurrent } = useResourceWindow()
  const request = useRef<AbortController | null>(null)
  const writing = useRef(false)
  const mounted = useRef(false)

  /** 接收可选上页末项 after，返回加载 Promise。新请求取消旧查询，防止恢复后迟到的分页将旧项加回。 */
  const load = useCallback(async (after?: RecycledPlanItem) => {
    request.current?.abort()
    if (!visibility || document.hidden) return
    const control = new AbortController()
    request.current = control
    setLoading(true)
    setError('')
    try {
      const page = await planApi.recycled(projectId, control.signal, after)
      if (control.signal.aborted) return
      setItems(prev => after ? [...prev, ...page.items] : page.items)
      setMore(page.more)
    } catch (e) {
      if (control.signal.aborted) return
      // 失去访问资格或恢复代次变化时，不能沿用已缓存的任务名称和批次。
      if ([401, 403, 409].includes((e as { status?: number })?.status || 0)) {
        setItems([])
        setMore(false)
      }
      setError(e instanceof Error ? e.message : '回收站加载失败')
    } finally {
      if (!control.signal.aborted) setLoading(false)
    }
  }, [projectId, visibility])

  // 卸载时只取消读取。已发送的变更需要等待服务端回执，不能因切换项目重复写入。
  useLayoutEffect(() => {
    setItems([])
    setMore(false)
    setError('')
    mounted.current = true
    void load()
    return () => { mounted.current = false; request.current?.abort() }
  }, [load])
  useLiveEvent(event => {
    if (!writing.current && (event.type === 'projects.changed' || event.type === 'reset')) void load()
  })

  /** 接收 item（回收项）与可选 confirmation（计划项清理确认），返回操作 Promise。两类写入共用同步互斥标志。
   * 未传确认参数时才走恢复。请求失败保留错误和原行，登记延迟视为已提交并提示，不重复删除。 */
  const submit = async (item: RecycledPlanItem, confirmation?: string) => {
    const cleanup = confirmation !== undefined
    if (!isCurrent() || writing.current || loading || (cleanup && !confirmation)) return
    writing.current = true
    setCleaning(cleanup)
    setSaving(item.lifecycle.batch)
    setError('')
    try {
      const receipt = cleanup
        ? await planApi.cleanupPlan(projectId, item, confirmation)
        : await planApi.restore(projectId, item)
      if (!mounted.current || !isCurrent()) return
      const warning = recycleWarning(receipt)
      notify(warning || (cleanup ? '已永久清理「' : '已恢复「') + item.title + '」', !!warning)
      onChanged()
      await load()
    } catch (e) {
      if (mounted.current && isCurrent()) setError(e instanceof Error ? e.message : cleanup ? '清理结果未确认，请刷新回收站' : '恢复失败')
    } finally {
      writing.current = false
      if (mounted.current) setSaving('')
    }
  }

  return (
    <Dialog title="计划回收站" description="默认保留 30 天。恢复里程碑只会重新显示仍属于它的任务。"
      onClose={() => { if (!writing.current) onClose() }}
      footer={<button type="button" className="ui-btn" disabled={!!saving} onClick={onClose}>关闭</button>}>
      <div className="max-h-[55vh] space-y-3 overflow-y-auto" aria-busy={loading || !!saving}>
        {error && <Notice tone="error">{error} <button type="button" className="ui-btn" onClick={() => void load()}>刷新</button></Notice>}
        {!items.length && !loading && !error && <p className="py-6 text-center text-sm text-muted">当前项目没有已回收的需求、任务或里程碑</p>}
        {items.map(item => (
          <RecycleRow key={item.kind + '/' + item.id + '/' + item.lifecycle.batch} project={projectId} kind={item.kind} id={item.id}
            batch={item.lifecycle.batch} title={(item.kind === 'iteration' ? '迭代' : item.kind === 'requirement' ? '需求' : item.kind === 'task' ? '任务 #' + item.number : '里程碑') + ' · ' + item.title}
            onCleanup={confirmation => void submit(item, confirmation)}
            at={item.lifecycle.recycled_at} expires={item.lifecycle.expires_at} disabled={loading || !!saving}>
            <button type="button" className="ui-btn shrink-0" aria-label={'恢复' + item.title} disabled={loading || !!saving} onClick={() => void submit(item)}>
              {!cleaning && saving === item.lifecycle.batch ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RotateCcw className="h-3.5 w-3.5" />} 恢复
            </button>
          </RecycleRow>
        ))}
        {loading && <p role="status" className="text-center text-sm text-muted">正在读取回收站…</p>}
        {more && !loading && <button type="button" disabled={!!saving} className="ui-btn w-full" onClick={() => void load(items[items.length - 1])}>加载更多</button>}
      </div>
    </Dialog>
  )
}
