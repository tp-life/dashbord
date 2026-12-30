/** 环境管理与分配分开提交，创建环境不会隐式改绑实例。每次写入核对编辑开始时的环境或实例版本。 */
import { useLayoutEffect, useRef, useState } from 'react'
import { api, Dialog, Notice, useLiveEvent, type Deployment } from '../runtime'
import { checkedEnvironments, environmentLabel, risks, sameAssignment, sameDefinition, sameEnvironment, type Environment, type Risk } from '../environments'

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
  const [readError, setReadError] = useState('')
  const [busy, setBusy] = useState(false)
  const [currentChanged, setCurrentChanged] = useState(false)
  const saving = useRef(false)
  const active = useRef(false)
  const visibility = useRef(0)
  const url = '/api/deployment-environments/' + encodeURIComponent(project)
  const selected = list.find(e => e.id === selection)
  const dirty = selection !== (instance?.environment_id || '')
  const stale = dirty && !!selection && (!confirmed || !sameDefinition(confirmed, selected))
  const editChanged = !!edit && !loading && !readError && !sameDefinition(edit, list.find(row => row.id === edit.id))
  const blocked = loading || !!readError || currentChanged
  const invalid = busy || blocked || edit !== undefined || !dirty || stale

  // 关闭或切换实例后仍允许服务端完成已经发出的写入，迟到的回执不得关闭新弹窗。
  useLayoutEffect(() => {
    active.current = true
    /** 无参数或返回值。页面离开或从后台恢复时重读环境，保留未提交的编辑内容。 */
    function refreshWindow() {
      visibility.current++
      setRefresh(value => value + 1)
    }
    document.addEventListener('visibilitychange', refreshWindow)
    window.addEventListener('pagehide', refreshWindow)
    window.addEventListener('pageshow', refreshWindow)
    return () => {
      active.current = false
      document.removeEventListener('visibilitychange', refreshWindow)
      window.removeEventListener('pagehide', refreshWindow)
      window.removeEventListener('pageshow', refreshWindow)
    }
  }, [])

  useLiveEvent(event => {
    if (['deploy.environments.changed', 'deploy.configuration.changed', 'hosts.changed', 'features.changed', 'projects.changed', 'reset'].includes(event.type)) {
      setRefresh(value => value + 1)
    }
  })
  useLayoutEffect(() => {
    const ctl = new AbortController()
    setLoading(true)
    if (document.hidden) return
    // 实例改绑不一定改变环境列表，环境更名也不改变实例版本。并行读取两者，旧请求取消时整组丢弃。
    const options = { signal: ctl.signal, cache: 'no-store' as const }
    const latest = instance ? api<Deployment>('/api/deployments/' + encodeURIComponent(instance.id), options) : undefined
    Promise.all([api<Environment[]>(url, options), latest]).then(([items, fresh]) => {
      if (ctl.signal.aborted) return
      const rows = checkedEnvironments(project, items)
      // 观察到原实例变化后必须重新打开。即使后续刷新恢复同名环境，也不能替用户重新确认。
      if (instance && (instance.project_id !== project || !fresh || !sameAssignment(instance, fresh, rows))) {
        setCurrentChanged(true)
      }
      setList(rows)
      setReadError('')
      // 所选环境一度消失或被更名后，即使再次恢复也要求主动重选。
      setConfirmed(old => old && rows.some(row => sameDefinition(old, row)) ? old : undefined)
    }).catch(reason => {
      if (ctl.signal.aborted) return
      setConfirmed(undefined)
      setList([])
      setReadError(reason instanceof Error ? reason.message : '无法读取部署环境')
    }).finally(() => { if (!ctl.signal.aborted) setLoading(false) })
    return () => ctl.abort()
  }, [url, project, instance, refresh])

  /** 接收 row（当前定义，空值表示新增），切换草稿，无返回值或外部写入。风险必须由用户主动选择。 */
  function begin(row: Environment | null) {
    setEdit(row)
    setName(row?.name || '')
    setRisk(row?.risk || '')
    setError('')
  }

  /** 接收 assign（是否确认实例分配），返回异步完成状态。未收到匹配回执时保留草稿，禁止自动重放服务端写入。 */
  async function save(assign: boolean) {
    if (!active.current || document.hidden || saving.current || blocked || (assign ? !instance || invalid : !risk || !name.trim() || edit === undefined || editChanged)) return
    const started = visibility.current
    saving.current = true
    setBusy(true)
    setError('')
    try {
      if (assign && instance) {
        const result = await api<Deployment>('/api/deployments/' + encodeURIComponent(instance.id) + '/environment', {
          method: 'PUT', body: JSON.stringify({
            updated_at: instance.updated_at, project_id: project, host_id: instance.host_id, previous: instance.environment_id || '',
            previous_name: instance.environment_name || '', previous_risk: instance.environment_risk || '',
            environment: selected || { id: '' }, clear: !selection,
          }),
        })
        if (!active.current || document.hidden || visibility.current !== started) return
        if (result.id !== instance.id || result.project_id !== project || result.host_id !== instance.host_id ||
            !result.updated_at || result.updated_at === instance.updated_at ||
            (result.environment_id ?? '') !== selection || !sameEnvironment(result, selected)) throw new Error('实例分配结果未知，请刷新核对')
        changed()
        if (result.sync_pending) setError('已保存到本机，待补登同步记录，请关闭后刷新。')
        else close()
      } else {
        const result = await api<Environment>(url, { method: 'POST', body: JSON.stringify({
          id: edit?.id || '', previous: edit?.name || '', name: name.trim(), risk,
        }) })
        if (!active.current || document.hidden || visibility.current !== started) return
        if (result.project_id !== project || !result.id || result.risk !== risk || result.name !== name.trim() ||
            (edit ? result.id !== edit.id || result.builtin !== edit.builtin : result.builtin || list.some(row => row.id === result.id))) {
          throw new Error('环境保存结果未知，请刷新核对')
        }
        setEdit(undefined)
        setRefresh(value => value + 1)
        changed()
      }
    } catch (reason) {
      if (!active.current || document.hidden || visibility.current !== started) return
      setError(reason instanceof Error ? reason.message : '保存失败，请刷新核对')
      setRefresh(value => value + 1)
      changed()
    } finally {
      saving.current = false
      if (active.current) {
        setBusy(false)
        // 跨窗口的写入可能已成功。提醒核对并重读，不能在新窗口关闭表单或自动重试。
        if (document.hidden || visibility.current !== started) {
          setError('保存期间窗口已切换，请先核对最新环境和实例。')
          setRefresh(value => value + 1)
          changed()
        }
      }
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
      {readError && <Notice tone="error">{readError}
        <button type="button" className="ui-btn ml-2" disabled={loading} onClick={() => setRefresh(value => value + 1)}>重新读取</button>
      </Notice>}
      {currentChanged && <Notice tone="warn">实例或原环境已变化，请关闭后重新选择实例。</Notice>}
      {editChanged && <Notice tone="warn">正在编辑的环境已变化，请保留需要的文字，取消编辑后重新选择。</Notice>}
      {instance && <p>当前环境 · {environmentLabel(instance)}</p>}
      <p className="text-xs text-muted">预发、生产和未分类实例须人工确认。更名将影响该项目下引用此环境的所有实例，不会触发部署。</p>
      {stale && !loading && <p role="alert">所选环境已变化，请重新选择并确认。</p>}
      {loading && <p role="status">正在读取环境…</p>}
      <fieldset className="space-y-2" disabled={blocked || busy || edit !== undefined}>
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
      {edit !== undefined && <fieldset disabled={busy || blocked} className="space-y-2 rounded border border-hairline p-3">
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
          <button type="button" className="ui-btn ui-btn-primary" disabled={editChanged || !risk || !name.trim() || name.trim() === edit?.name}
            onClick={() => void save(false)}>保存环境</button>
        </div>
      </fieldset>}
    </div>
  </Dialog>
}
