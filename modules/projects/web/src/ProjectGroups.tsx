/** 项目组管理与归属筛选。只使用项目自己的目录请求，当前筛选和待确认输入不持久化。 */
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { FolderTree, RotateCcw } from 'lucide-react'
import type { ProjectSummary } from './api'
import { RecycleRow } from './RecycleRow'
import { api, Dialog, Notice, useLiveEvent, useShell } from './runtime'

/** 已恢复组仍有批次。只有回收时间存在时才隐藏该组。 */
interface Group {
  id: string
  name: string
  updated_at: string
  lifecycle?: { batch: string; recycled_at?: string; expires_at?: string }
}

/** 分组仅携带项目版本，不包含仓库资料。原组不可用时仍允许明确清空。 */
interface Member { project_id: string; group_id: string; updated_at: string }
interface Catalog { groups: Group[]; members: Member[] }
type Command =
  | { action: 'create'; name: string }
  | { action: 'cleanup'; id: string; batch: string; confirmation: string }
  | { action: 'rename' | 'dissolve' | 'restore'; id: string; expected: string; name?: string; batch?: string }
  | { action: 'assign'; project_id: string; expected: string; previous: string; id: string; target_version?: string }

const endpoint = '/api/projects-hub/groups'

/** 接收 reload（重新加载项目列表的异步函数），返回目录、筛选索引和写操作。读取失败保留项目访问，暂停分组编辑。 */
export function useProjectGroups(reload: () => Promise<void>) {
  const { notify } = useShell()
  const [catalog, setCatalog] = useState<Catalog>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const writing = useRef(false)
  const request = useRef<AbortController | null>(null)

  /** 无参数，返回目录读取任务。后发请求取消前一次，避免延迟回包覆盖同步后的版本。 */
  const load = useCallback(async () => {
    request.current?.abort()
    const control = new AbortController()
    request.current = control
    try {
      const next = await api<Catalog>(endpoint, { signal: control.signal })
      if (control.signal.aborted) return
      setCatalog(next)
      setError('')
    } catch (e) {
      if (control.signal.aborted) return
      // 暂时断网可以继续展示旧数据。权限撤销时必须清掉当前工作区缓存的名称和标识。
      const status = (e as { status?: number })?.status
      if (status === 401 || status === 403) {
        setCatalog(undefined)
      }
      setError(e instanceof Error ? e.message : '分组加载失败')
    }
  }, [])
  useEffect(() => {
    void load()
    return () => request.current?.abort()
  }, [load])
  useLiveEvent(event => {
    if (!writing.current && (event.type === 'projects.changed' || event.type === 'reset')) void load()
  })

  /** 提交 cmd（单个分组命令），返回是否已保存。失败不自动重试，特别是创建操作的回执可能在传输时丢失。 */
  async function submit(cmd: Command): Promise<boolean> {
    if (writing.current || error) return false
    writing.current = true
    setBusy(true)
    try {
      // 清理只提交服务端签发的范围确认和原批次。请求中断也要重新读取目录，禁止自动重放。
      const path = cmd.action === 'cleanup' ? endpoint + '/' + encodeURIComponent(cmd.id) + '/cleanup' : endpoint
      const body = cmd.action === 'cleanup'
        ? { kind: 'group', id: cmd.id, batch: cmd.batch, confirmation: cmd.confirmation }
        : cmd
      const result = await api<{ warning?: string }>(path, { method: 'POST', body: JSON.stringify(body) })
      notify(result.warning || (cmd.action === 'cleanup' ? '项目组已永久清理，项目已保留' : '项目分组已更新'), !!result.warning)
      void reload()
      return true
    } catch (e) {
      notify(e instanceof Error ? e.message : '修改分组失败，请核对当前状态', true)
      return false
    } finally {
      writing.current = false
      await load()
      setBusy(false)
    }
  }

  // 已解散的组按未分组展示。保留原归属索引，明确解除和改入另一组都能阻止后续恢复误关联。
  const index = useMemo(() => {
    const groups = new Map<string, Group>()
    const names = new Map<string, number>()
    const labels = new Map<string, string>()
    const members = new Map<string, Member>()
    const counts = new Map<string, number>()
    const recycled: Group[] = []
    // 离线设备可能分别创建同名组。保留两份独立标识，选择和二次确认时显示可区分的短标识。
    for (const group of catalog?.groups ?? []) names.set(group.name, (names.get(group.name) ?? 0) + 1)
    for (const group of catalog?.groups ?? []) {
      labels.set(group.id, names.get(group.name) === 1 ? group.name : group.name + ' · ' + group.id.slice(0, 8))
      if (group.lifecycle?.recycled_at) recycled.push(group)
      else groups.set(group.id, group)
    }
    for (const item of catalog?.members ?? []) {
      members.set(item.project_id, item)
      counts.set(item.group_id, (counts.get(item.group_id) ?? 0) + 1)
    }
    return { groups, labels, members, counts, recycled }
  }, [catalog])
  return { ...index, submit, load, busy, error, loaded: !!catalog }
}

export type GroupController = ReturnType<typeof useProjectGroups>

/** 接收 model（目录控制器）与 projects（项目列表），返回管理弹窗。编辑开始时固定目标版本，不能自动套用刷新后的版本。 */
export function ProjectGroups({ model, projects }: { model: GroupController; projects: ProjectSummary[] }) {
  const [open, setOpen] = useState(false)
  const [name, setName] = useState('')
  const [editing, setEditing] = useState<Group>()
  const [dissolving, setDissolving] = useState<Group>()
  const [query, setQuery] = useState('')
  const active = [...model.groups.values()]
  const disabled = model.busy || !!model.error || !model.loaded
  // 大项目集只渲染当前搜索命中的前五十项，避免每次敲键重复创建大量组选择器。
  const [limit, setLimit] = useState(50)
  const matched = open ? projects.filter(p => p.name.toLowerCase().includes(query.trim().toLowerCase())) : []

  /** 无参数，清空临时表单并关闭弹窗，无返回值。提交期间保留当前确认目标。 */
  function close() {
    if (model.busy) return
    setName('')
    setQuery('')
    setLimit(50)
    setEditing(undefined)
    setDissolving(undefined)
    setOpen(false)
  }

  /** 无参数，保存组名，返回完成任务。服务端校验失败时保留输入供修改。 */
  async function saveName() {
    const ok = await model.submit(editing
      ? { action: 'rename', id: editing.id, expected: editing.updated_at, name }
      : { action: 'create', name })
    if (ok) {
      setEditing(undefined)
      setName('')
    }
  }

  /** 按 item（原归属）和 id（目标组，空值为明确解除）提交一次，返回保存结果。过期版本由服务端拒绝。 */
  function assign(item: Member, id: string) {
    return model.submit({ action: 'assign', id, previous: item.group_id, expected: item.updated_at,
      project_id: item.project_id, target_version: model.groups.get(id)?.updated_at })
  }

  return <>
    <button type="button" className="ui-btn" onClick={() => setOpen(true)}>
      <FolderTree className="h-3.5 w-3.5" /> 项目组
    </button>
    {open && <Dialog title="管理项目组" description="每个项目可加入一个组。移动项目不会修改目录、仓库或运行配置。"
      onClose={close} footer={<button type="button" className="ui-btn" disabled={model.busy} onClick={close}>完成</button>}>
      <div className="max-h-[60vh] space-y-4 overflow-y-auto" aria-busy={model.busy}>
        {model.error && <Notice tone="error">{model.error} <button type="button" className="ui-btn" onClick={() => void model.load()}>重试</button></Notice>}
        <form className="flex flex-wrap gap-2" onSubmit={e => { e.preventDefault(); if (!disabled && name.trim()) void saveName() }}>
          <input aria-label="项目组名称" className="ui-input min-w-0 flex-1" placeholder={editing ? '新名称' : '新项目组名称'}
            disabled={disabled} value={name} onChange={e => setName(e.target.value)} />
          <button className="ui-btn ui-btn-primary" disabled={disabled || !name.trim()}>{editing ? '保存名称' : '新建组'}</button>
          {editing && <button type="button" className="ui-btn" disabled={model.busy} onClick={() => { setEditing(undefined); setName('') }}>取消</button>}
        </form>
        <div className="space-y-2">
          {active.map(g => <div key={g.id} className="flex flex-wrap items-center gap-2 text-sm">
            <span className="min-w-0 flex-1 truncate" title={g.name}>{model.labels.get(g.id)} · {model.counts.get(g.id) || 0} 个项目</span>
            <button type="button" className="ui-btn ui-btn-sm" disabled={disabled} onClick={() => { setEditing(g); setName(g.name); setDissolving(undefined) }}>改名</button>
            <button type="button" className="ui-btn ui-btn-sm" disabled={disabled || !!editing} onClick={() => setDissolving(g)}>解散</button>
          </div>)}
          {dissolving && <div className="space-y-2 rounded-lg border border-line p-3 text-sm">
            <p>解散「{model.labels.get(dissolving.id) ?? dissolving.name}」后，项目会显示为未分组。可在项目回收站恢复，已改组的项目不会移回。</p>
            <button type="button" className="ui-btn mr-2" disabled={model.busy} onClick={() => setDissolving(undefined)}>取消</button>
            <button type="button" className="ui-btn text-tone-warn" disabled={disabled} onClick={async () => {
              await model.submit({ action: 'dissolve', id: dissolving.id, expected: dissolving.updated_at })
              setDissolving(undefined)
            }}>确认解散</button>
          </div>}
        </div>
        {projects.length > 0 && <section className="space-y-2 border-t border-line pt-3">
          <h3 className="font-medium">分配项目</h3>
          <input className="ui-input w-full" aria-label="查找项目" placeholder="按项目名称查找" value={query} onChange={e => { setLimit(50); setQuery(e.target.value) }} />
          {matched.slice(0, limit).map(p => {
            const item = model.members.get(p.id)
            const inactive = item && item.group_id && !model.groups.has(item.group_id) ? item.group_id : ''
            return <label key={p.id} className="flex flex-wrap items-center gap-2 text-sm">
              <span className="min-w-0 flex-1 truncate" title={p.name}>{p.name}{p.archived ? '（已归档）' : ''}</span>
              <select className="ui-select max-w-[60%]" aria-label={p.name + ' 的项目组'} disabled={disabled || !item} value={item?.group_id ?? ''}
                onChange={e => { if (item) void assign(item, e.target.value) }}>
                {inactive && <option disabled value={inactive}>未分组（保留原关联）</option>}
                <option value="">{inactive ? '解除原关联' : '未分组'}</option>
                {active.map(g => <option key={g.id} value={g.id}>{model.labels.get(g.id)}</option>)}
              </select>
            </label>
          })}
          {matched.length > limit && <button className="ui-btn" type="button" onClick={() => setLimit(limit + 50)}>加载更多项目</button>}
        </section>}
      </div>
    </Dialog>}
  </>
}

/** 接收 model（当前组目录）和 disabled（项目回收站忙碌标记），返回待恢复组列表。只恢复用户看到的具体批次。 */
export function RecycledGroups({ model, disabled }: { model: GroupController; disabled: boolean }) {
  if (model.error) return <Notice tone="error">项目组暂不可用 <button className="ui-btn" type="button" onClick={() => void model.load()}>重试</button></Notice>
  if (!model.recycled.length) return null
  return <section className="space-y-2 rounded-lg border border-line p-3 text-sm">
    <h3 className="font-medium">已解散的项目组</h3>
    <p className="text-muted">只恢复仍保留原关联的项目，已改组或主动解除的项目保持不变。</p>
    <p className="text-xs text-muted">解散后默认保留 30 天，到期不会自动删除。永久清理只移除组和关联。</p>
    {model.recycled.map(g => {
      // 组重新解散后必须重新展开预检。若旧数据没有完整的保留期限，不签发任何清理请求。
      const life = g.lifecycle
      if (!life?.recycled_at || !life.expires_at || !life.batch) return <Notice key={g.id} tone="error">「{g.name}」的回收批次不完整，请刷新后核对。</Notice>
      return <RecycleRow key={g.id + '/' + life.batch} kind="group" project="" id={g.id}
        batch={life.batch} title={model.labels.get(g.id) ?? g.name} at={life.recycled_at} expires={life.expires_at}
        disabled={disabled || model.busy}
        onCleanup={confirmation => void model.submit({ action: 'cleanup', id: g.id, batch: life.batch, confirmation })}>
        <button className="ui-btn" type="button" disabled={disabled || model.busy} onClick={() => void model.submit({
          action: 'restore', id: g.id, expected: g.updated_at, batch: life.batch,
        })}><RotateCcw className="h-3.5 w-3.5" /> 恢复组</button>
      </RecycleRow>
    })}
  </section>
}
