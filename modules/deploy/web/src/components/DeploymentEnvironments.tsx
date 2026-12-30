/** 环境管理与分配分开提交，创建环境不会隐式改绑实例。每次写入核对编辑开始时的环境或实例版本。 */
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice, useLiveEvent, type Deployment } from '../runtime'
import { environmentLabel, risks, type Environment, type Risk } from '../environments'

type Props = { project: string; instance?: Deployment; close: () => void; changed: () => void }

/** 接收项目标识、可选实例与刷新和关闭回调，返回环境管理对话框。远端变化后保留用户输入，写冲突不自动重试。 */
export function DeploymentEnvironments({ project, instance, close, changed }: Props) {
  const [list, setList] = useState<Environment[]>([])
  const [edit, setEdit] = useState<Environment | null>()
  const [name, setName] = useState('')
  const [risk, setRisk] = useState<Risk | ''>('')
  // 用户核对的是具体的名称和风险。刷新后若所选项更名，须再次选择，避免把新名称当成已确认的目标。
  const [confirmed, setConfirmed] = useState<Environment>()
  const [selection, setSelection] = useState(instance?.environment_id || '')
  const [loading, setLoading] = useState(true)
  const [refresh, setRefresh] = useState(0)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const saving = useRef(false)
  const url = '/api/deployment-environments/' + encodeURIComponent(project)
  const selected = list.find(e => e.id === selection)
  const dirty = selection !== (instance?.environment_id || '')
  const stale = dirty && !!selection && (!selected || !confirmed || selected.id !== confirmed.id || selected.name !== confirmed.name || selected.risk !== confirmed.risk)
  const invalid = busy || loading || edit !== undefined || !dirty || stale

  useLiveEvent(event => {
    if (event.type === 'deploy.environments.changed' || event.type === 'projects.changed' || event.type === 'reset') {
      setRefresh(value => value + 1)
    }
  })
  useEffect(() => {
    const ctl = new AbortController()
    setLoading(true)
    api<Environment[]>(url, { signal: ctl.signal, cache: 'no-store' }).then(items => {
      if (!ctl.signal.aborted) setList(items)
    }).catch(reason => {
      if (!ctl.signal.aborted) { setList([]); setError(reason instanceof Error ? reason.message : '无法读取部署环境') }
    }).finally(() => { if (!ctl.signal.aborted) setLoading(false) })
    return () => ctl.abort()
  }, [url, refresh])

  /** 接收 row（当前定义，空值表示新增），切换草稿，无返回值或外部写入。风险必须由用户主动选择。 */
  function begin(row: Environment | null) {
    setEdit(row)
    setName(row?.name || '')
    setRisk(row?.risk || '')
    setError('')
  }

  /** 接收 assign（是否确认实例分配），返回异步完成状态。未收到匹配回执时保留草稿，禁止自动重放服务端写入。 */
  async function save(assign: boolean) {
    if (saving.current || loading || (assign ? invalid : !risk || !name.trim() || edit === undefined)) return
    saving.current = true
    setBusy(true)
    setError('')
    try {
      if (assign && instance) {
        const result = await api<Deployment>('/api/deployments/' + encodeURIComponent(instance.id) + '/environment', {
          method: 'PUT', body: JSON.stringify({
            updated_at: instance.updated_at, project_id: project, host_id: instance.host_id, previous: instance.environment_id || '',
            environment: selected || { id: '' }, clear: !selection,
          }),
        })
        if (result.id !== instance.id || (result.environment_id || '') !== selection) throw new Error('实例分配结果未知，请刷新核对')
        changed()
        if (result.sync_pending) setError('已保存到本机，待补登同步记录，请关闭后刷新。')
        else close()
      } else {
        const result = await api<Environment>(url, { method: 'POST', body: JSON.stringify({
          id: edit?.id || '', previous: edit?.name || '', name: name.trim(), risk,
        }) })
        if (result.project_id !== project || !result.id) throw new Error('环境保存结果未知，请刷新核对')
        setEdit(undefined)
        setRefresh(value => value + 1)
        changed()
      }
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : '保存失败，请刷新核对')
      setRefresh(value => value + 1)
      changed()
    } finally {
      saving.current = false
      setBusy(false)
    }
  }

  return <Dialog open title={instance ? '分配部署环境' : '管理部署环境'}
    description={instance ? [instance.project_name, instance.host_name, instance.instance_name || instance.service_name].filter(Boolean).join(' · ') : '环境按项目管理，更名保留风险和实例关联。'}
    onClose={() => { if (!saving.current) close() }}
    footer={<>
      <button type="button" className="ui-btn" disabled={busy} onClick={close}>关闭</button>
      {instance && <button type="button" className="ui-btn ui-btn-primary" disabled={invalid} onClick={() => void save(true)}>
        {selection ? '确认分配' : '解除分配'}</button>}
    </>}>
    <div className="space-y-3 text-sm">
      {error && <Notice tone="error">{error}</Notice>}
      {instance && <p>当前环境 · {environmentLabel(instance)}</p>}
      <p className="text-xs text-muted">预发、生产和未分类实例须人工确认。更名将影响该项目下引用此环境的所有实例，不会触发部署。</p>
      {stale && !loading && <p role="alert">所选环境已变化，请重新选择并确认。</p>}
      {loading && <p role="status">正在读取环境…</p>}
      <fieldset className="space-y-2" disabled={loading || busy || edit !== undefined}>
        {instance && <label className="flex items-center gap-2">
          <input type="radio" name="deploy-environment" checked={!selection} onChange={() => setSelection('')} />未分配
        </label>}
        {list.map(row => <div key={row.id} className="flex items-center gap-2">
          <label className="flex min-w-0 flex-1 items-center gap-2">
            {instance && <input type="radio" name="deploy-environment" checked={!stale && selection === row.id} onChange={() => { setConfirmed(row); setSelection(row.id) }} />}
            <span className="break-all">{row.name}</span>
            <span className="shrink-0 text-xs text-muted">{risks[row.risk]}风险 · {row.builtin ? '内置' : row.id.slice(-6)}</span>
          </label>
          <button type="button" className="ui-btn h-7" onClick={() => begin(row)}>更名</button>
        </div>)}
        <button type="button" className="ui-btn" onClick={() => begin(null)}>新增环境</button>
      </fieldset>
      {edit !== undefined && <fieldset disabled={busy || loading} className="space-y-2 rounded border border-hairline p-3">
        <label className="block">环境名称
          <input className="ui-input mt-1 w-full" maxLength={48} value={name} onChange={e => setName(e.target.value)} />
        </label>
        <label className="block">风险级别
          <select className="ui-input mt-1 w-full" value={risk} disabled={!!edit} onChange={e => setRisk(e.target.value as Risk | '')}>
            <option value="">选择风险级别</option>
            {Object.entries(risks).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
          </select>
        </label>
        <div className="flex gap-2">
          <button type="button" className="ui-btn" onClick={() => setEdit(undefined)}>取消编辑</button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={!risk || !name.trim() || name.trim() === edit?.name}
            onClick={() => void save(false)}>保存环境</button>
        </div>
      </fieldset>}
    </div>
  </Dialog>
}
