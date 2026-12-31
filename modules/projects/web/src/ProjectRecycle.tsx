/** 项目批次操作只保留当前窗口的预览，切换目标、服务端冲突或窗口关闭时必须重新查询。 */
import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { RecycledGroups, useProjectGroups, type GroupController } from './ProjectGroups'
import { ReferenceImpact } from './ReferenceImpact'
import { Loader2, RotateCcw, Trash2 } from 'lucide-react'
import { useResourceSuspension, useResourceWindow } from './useResourceVisibility'
import { RecycleRow } from './RecycleRow'
import { checkedProjectImpact, recycleWarning, type ProjectImpact } from './recycleReceipt'
import { api, Dialog, Notice, Page, PageHeader, useLiveEvent, useShell } from './runtime'

/** 被回收项目的分页摘要。批次只用于辨别目标，不能代替服务端预检。 */
interface RecycledProject {
  id: string
  name: string
  batch: string
  recycled_at: string
  expires_at: string
}

/** 按项目 id 与选中的可选批次加载预检，返回确认弹窗。读取错误可刷新，写入失败后必须重新预检。 */
export function ProjectBatchDialog({ id, batch, onClose, onDone }: {
  id: string
  batch?: string
  onClose: () => void
  onDone: () => void
}) {
  const { notify } = useShell()
  const [value, setValue] = useState<ProjectImpact>()
  const [error, setError] = useState('')
  const [seq, setSeq] = useState(0)
  const [busy, setBusy] = useState(false)
  const writing = useRef(false)
  const mounted = useRef(false)
  const path = '/api/projects-hub/' + encodeURIComponent(id) + '/recycle/'
  const label = batch ? '恢复项目' : '移入回收站'

  const preview = useRef<AbortController | null>(null)
  // 预览失效不取消已提交的写入。等待原回执期间禁用重读，防止用另一批项目的结果覆盖写入提示。
  useResourceSuspension(() => {
    preview.current?.abort()
    setValue(undefined)
    if (!writing.current) setError('页面已离开，请重新预览项目影响')
  })
  // 只允许当前请求填充预览。恢复列表中的旧行不能主动切换到同一项目的新批次。
  useLayoutEffect(() => {
    const control = new AbortController()
    mounted.current = true
    preview.current = control
    if (document.hidden) return () => { mounted.current = false; control.abort() }
    setError('')
    setValue(undefined)
    void api<ProjectImpact>(path + 'preview', { signal: control.signal, cache: 'no-store' }).then(result => {
      if (control.signal.aborted) return
      setValue(checkedProjectImpact(result, id, batch))
    }).catch(e => {
      if (!control.signal.aborted) setError(e instanceof Error ? e.message : '读取项目影响失败')
    })
    return () => { mounted.current = false; control.abort() }
  }, [id, batch, path, seq])

  const deploy = value?.deployment
  const blocked = !batch && !!(value?.active || deploy?.jobs)
  /** 无参数，提交已确认的预览，返回 Promise。写入不跟随页面卸载取消，部分登记成功只提示，不自动重放。 */
  const submit = async () => {
    if (document.hidden || preview.current?.signal.aborted || !value || value.id !== id || value.batch !== batch || blocked || writing.current) return
    writing.current = true
    setBusy(true)
    try {
      const receipt = await api<{ ok: boolean; warning?: string }>(path + 'project', {
        method: 'POST', body: JSON.stringify({ action: batch ? 'restore' : 'recycle', token: value.token, batch }),
      })
      if (!mounted.current) return
      const warning = recycleWarning(receipt)
      notify(warning || (batch ? '已恢复「' + value.name + '」' : '「' + value.name + '」已移入回收站'), !!warning)
      onDone()
    } catch (e) {
      if (!mounted.current) return
      setValue(undefined)
      setError(e instanceof Error ? e.message : '操作未确认，请重新核对项目状态')
    } finally {
      writing.current = false
      if (mounted.current) setBusy(false)
    }
  }

  return (
    <Dialog title={batch ? '恢复项目' : '回收项目'} description={batch ? '只恢复项目可见性，不启动脚本或服务。' : '默认保留 30 天，到期后不会自动删除。可从全部项目的回收站恢复。'}
      onClose={() => { if (!writing.current) onClose() }}
      footer={<>
        <button type="button" className="ui-btn" disabled={busy} onClick={onClose}>取消</button>
        {error || blocked
          ? <button type="button" className="ui-btn" onClick={() => setSeq(n => n + 1)}>重新预览</button>
          : <button type="button" className={batch ? 'ui-btn ui-btn-primary' : 'ui-btn ui-btn-danger'} disabled={!value || busy} onClick={() => void submit()}>
            {busy && <Loader2 className="h-4 w-4 animate-spin" />}{label}
          </button>}
      </>}>
      {error ? <Notice tone="error">{error}</Notice> : !value ? <p role="status">正在核对项目和关联服务…</p> :
        <div className="space-y-3 text-sm">
          <p className="break-words font-medium">{value.name}{value.archived && ' · 已归档'}</p>
          <div className="grid grid-cols-2 gap-2 rounded-lg border border-line p-3">
            <span>{value.requirements} 个需求</span><span>{value.iterations} 个迭代</span><span>{value.tasks} 个任务</span><span>{value.milestones} 个里程碑</span>
            <span>{value.workflows} 个工作流版本</span><span>{value.profiles} 个运行配置版本</span><span>{value.plans} 个版本计划</span><span>{value.scripts} 个自定义脚本</span>
          </div>
          {value.independent > 0 && <p>{value.independent} 项已单独回收，恢复项目时仍留在计划回收站。</p>}
          {value.changed > 0 && <p>回收后有 {value.changed} 项增减或归属变化，按当前状态恢复，保留后续修改。</p>}
          {batch && value.archived && <p>恢复后仍在「已归档」中。</p>}
          <p>本机有 {value.pending} 项待同步，{value.conflicts} 个未解决冲突，{value.active} 个仓库或脚本操作执行中。</p>
          <p>{deploy ? '关联 ' + deploy.instances + ' 个部署实例，上次记录 ' + deploy.running + ' 个运行中、' + deploy.unknown + ' 个状态未知。当前有 ' + deploy.jobs + ' 个部署任务。' : '暂时无法核实部署实例与任务，请在部署模块核对。'}</p>
          <ReferenceImpact value={value.references} disabled={busy} />
          <p className="text-muted">仓库文件、部署实例及产物会保留。已有实例仍可从部署模块管理。</p>
          {blocked && <Notice tone="error">仍有操作执行中，请等任务结束后重新预览。</Notice>}
        </div>}
    </Dialog>
  )
}

/** 接收 groups（分组控制器）、inline（是否内嵌）与 onReload（重新加载全部项目的异步回调），返回回收站入口和按需加载的分页列表。加载失败可重试。 */
export function ProjectRecycle({ onReload, groups, inline = false }: { onReload: () => Promise<void>; groups: GroupController; inline?: boolean }) {
  const { notify } = useShell()
  const writing = useRef(false)
  const [saving, setSaving] = useState(false)
  const [open, setOpen] = useState(inline)
  const [target, setTarget] = useState<RecycledProject>()
  const [rows, setRows] = useState<RecycledProject[]>([])
  const [error, setError] = useState('')
  const [more, setMore] = useState(false)
  const [loading, setLoading] = useState(false)
  const request = useRef<AbortController | null>(null)
  const { visibility, isCurrent } = useResourceWindow()

  /** 按可选末行 after 读取下一页，返回 Promise。刷新会取消旧的分页请求，避免移除的行重新出现。 */
  const load = useCallback(async (after?: RecycledProject) => {
    request.current?.abort()
    if (!visibility || document.hidden) return
    const control = new AbortController()
    request.current = control
    setLoading(true)
    setError('')
    try {
      const suffix = after ? '?' + new URLSearchParams({ before: after.recycled_at, id: after.id }) : ''
      const page = await api<{ items: RecycledProject[]; more: boolean }>('/api/projects-hub/recycled-projects' + suffix, { signal: control.signal })
      if (control.signal.aborted) return
      setRows(previous => after ? [...previous, ...page.items] : page.items)
      setMore(page.more)
    } catch (e) {
      if (control.signal.aborted) return
      // 暂时断网可以继续展示旧数据。权限撤销时必须清掉当前工作区缓存的名称和标识。
      const status = (e as { status?: number })?.status
      if (status === 401 || status === 403 || status === 409) {
        setRows([])
        setMore(false)
      }
      setError(e instanceof Error ? e.message : '回收站读取失败')
    } finally {
      if (!control.signal.aborted) setLoading(false)
    }
  }, [visibility])

  // 进入后台或重新取得连接时撤下旧名称及展开的设备状态。已发出的写入独立完成，恢复后只读取。
  useLayoutEffect(() => {
    setRows([])
    setMore(false)
    setLoading(false)
    setError('')
    if (!open || target || !visibility) return
    void load()
    return () => request.current?.abort()
  }, [open, target, load, visibility])
  useLiveEvent(event => {
    if (!writing.current && open && !target && (event.type === 'projects.changed' || event.type === 'reset')) void load()
  })

  /** 接收 row（选中的项目批次）和 confirmation（本次预检摘要），返回提交完成的 Promise。
   * 写入期间暂停分页和事件刷新。请求结果不明时只重新读取，避免自动重试不可撤销的操作。 */
  async function cleanup(row: RecycledProject, confirmation: string) {
    if (writing.current || loading || !isCurrent()) return
    writing.current = true
    setSaving(true)
    try {
      const result = await api<{ ok: boolean; warning?: string }>('/api/projects-hub/' + encodeURIComponent(row.id) + '/recycle/cleanup', {
        method: 'POST', body: JSON.stringify({ kind: 'project', id: row.id, batch: row.batch, confirmation }),
      })
      if (!isCurrent()) return
      const warning = recycleWarning(result)
      setRows(previous => previous.filter(item => item.id !== row.id || item.batch !== row.batch))
      notify(warning || '已永久清理「' + row.name + '」及关联计划', !!warning)
    } catch (e) {
      if (isCurrent()) notify(e instanceof Error ? e.message : '清理结果未确认，请重新核对项目和同步状态', true)
    } finally {
      writing.current = false
      setSaving(false)
      if (isCurrent()) void load()
      void onReload().catch(() => notify('项目列表刷新失败，请重新加载', true))
    }
  }

  const busy = loading || saving || groups.busy
  const content = (
    <div className={inline ? 'space-y-3' : 'max-h-[55vh] space-y-3 overflow-y-auto'} aria-busy={busy}>
      <RecycledGroups model={groups} disabled={busy} />
      {error && <Notice tone="error">{error} <button className="ui-btn" type="button" disabled={busy} onClick={() => void load()}>重试</button></Notice>}
      {rows.map(row => <RecycleRow key={row.id + '/' + row.batch} project={row.id} kind="project" id={row.id}
        batch={row.batch} title={row.name} at={row.recycled_at} expires={row.expires_at} disabled={busy}
        onCleanup={confirmation => void cleanup(row, confirmation)}>
        <button type="button" className="ui-btn shrink-0" disabled={busy} onClick={() => setTarget(row)}>
          <RotateCcw className="h-3.5 w-3.5" /> 预览恢复
        </button>
      </RecycleRow>)}
      {loading ? <p role="status">正在加载…</p> : more ? <button type="button" className="ui-btn w-full" disabled={busy} onClick={() => void load(rows[rows.length - 1])}>加载更多</button>
        : !rows.length && !error && <p className="py-6 text-center text-sm text-muted">没有已回收的项目</p>}
    </div>
  )
  // 独立页面与原有弹窗使用同一套分页和批次预检。恢复后留在页面重读，不能直接复用上次的确认令牌。
  const preview = target && <ProjectBatchDialog key={JSON.stringify([target.id, target.batch])} id={target.id} batch={target.batch} onClose={() => setTarget(undefined)}
    onDone={() => { setTarget(undefined); setOpen(inline); void onReload() }} />
  if (inline) return <>{content}{preview}</>
  return <>
    <button type="button" className="ui-btn" onClick={() => { setRows([]); setMore(false); setOpen(true) }}>
      <Trash2 className="h-3.5 w-3.5" /> 项目回收站
    </button>
    {target ? preview : open &&
      <Dialog title="项目回收站" description="单独回收的任务和里程碑可在各项目的计划看板中恢复。"
        onClose={() => { if (!writing.current && !groups.busy) setOpen(false) }} footer={<button type="button" disabled={saving || groups.busy} className="ui-btn" onClick={() => setOpen(false)}>关闭</button>}>
        {content}
      </Dialog>}
  </>
}

/** 接收 onReload（项目目录重读函数），返回独立回收站页面。目录和项目组分别报告错误，无额外写入。 */
export function ProjectRecyclePage({ onReload }: { onReload: () => Promise<void> }) {
  const groups = useProjectGroups(onReload)
  return <Page>
    <PageHeader title="项目回收站" description="查看已回收的项目和项目组。单独回收的任务与里程碑可在所属项目的计划页恢复。" />
    <ProjectRecycle onReload={onReload} groups={groups} inline />
  </Page>
}
