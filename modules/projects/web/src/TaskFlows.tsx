/** 工作流编排属于项目模块。草稿与一次批准仅存在于本窗口，跨设备事件刷新列表并核对正在使用的配置版本。 */
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useExecutionScope } from './useExecutionScope'
import { useResourceWindow } from './useResourceVisibility'
import { api, Dialog, Notice, useLiveEvent } from './runtime'
import type { ProfilePreview, ProfileRuntime } from './api'
import { ProfileInputs, ProfileScope } from './ProfileInputs'
import { ProfileSummary } from './RunProfiles'

/** 便携步骤使用同组稳定引用，空项目指当前项目。 */
interface Step {
  key: string
  project?: string
  profile: string
  needs?: string[]
  outputs?: string[]
  idempotent?: boolean
  retries?: number
  stop?: boolean
  ready_seconds?: number
  cleanup?: boolean
}
interface Flow { name: string; parallel: number; failure: 'stop' | 'continue'; steps: Step[] }
interface Item { id: string; heads: string[]; versions: { id: string; flow: Flow | null }[] }
interface Choice { kind: 'task' | 'service'; port: number; project: string; project_name: string; profile: string; name: string; version: string }
interface Result { key: string; project: string; state: string; attempts: number; message?: string; run?: string; cleanup?: string }
interface Run {
  id: string; flow: string; version: string; name: string; at: string
  state: string; active: boolean; finishing?: boolean; resume_blocked?: boolean; steps: Record<string, Result>
}
interface Catalog { items: Item[]; choices: Choice[]; runs: Run[] }
/** 每步临时输入只跟随当前预检与批准。续办从空输入开始，避免历史记录变成凭据存储。 */
interface Scope { id: string; version: string; previous?: string; inputs?: Record<string, ProfileRuntime> }
interface Preview {
  differences?: string[]
  services?: Record<string, { name: string; existing: boolean }>
  token: string; definition: Flow; layers: string[][]; tasks: Record<string, ProfilePreview>
  choices: Record<string, Choice>; reuse: Record<string, boolean>
}
interface Props { project: string; enabled: boolean; select: (id: string) => void }

/** 接收 project（所属项目标识）、flow（流程定义）与 choices（当前可用配置），返回按步骤排列的版本键。
 * 只比较实际引用的配置，缺席以空位表示。无异常，运行记录轮询和无关配置变更不会清除用户输入。
 */
function workflowInputsKey(project: string, flow: Flow, choices: Choice[]) {
  return JSON.stringify(flow.steps.map(step => choices.find(choice =>
    choice.project === (step.project || project) && choice.profile === step.profile)?.version))
}

const labels: Record<string, string> = {
  running: '执行中', checking: '复核中', pending: '等待', success: '完成', error: '失败', skipped: '已跳过',
  cancelled: '已取消', reused: '已复用', interrupted: '已中断', unknown: '待核实', cleanup_required: '服务收尾待核实',
}

/** 接收项目、候选配置、草稿和更新函数，返回可编辑依赖图。改名同步替换引用，删除有后继的步骤前要求先解除依赖。 */
function FlowFields({ project, choices, flow, change }: {
  project: string; choices: Choice[]; flow: Flow; change: (next: Flow) => void
}) {
  /** 接收 i（步骤下标）和字段补丁，无返回值。拒绝重名，避免重命名时将两个依赖错误合并。 */
  function patch(i: number, fields: Partial<Step>) {
    const old = flow.steps[i].key
    const name = fields.key
    if (name !== undefined && flow.steps.some((s, index) => i !== index && s.key === name)) return
    change({ ...flow, steps: flow.steps.map((s, index) => {
      if (i === index) return { ...s, ...fields }
      if (name === undefined) return s
      return { ...s, needs: s.needs?.map(key => key === old ? name : key) }
    }) })
  }

  /** 无参数，追加唯一名称的空步骤，无返回值。要求用户主动选择配置，防止默认带入未审核任务。 */
  function add() {
    let n = flow.steps.length + 1
    while (flow.steps.some(s => s.key === '步骤' + n)) n++
    change({ ...flow, steps: [...flow.steps, { key: '步骤' + n, profile: '' }] })
  }

  return <div className="grid gap-3">
    <div className="flex flex-wrap items-end gap-2">
      <label className="flex-1">工作流名称<input className="ui-input w-full" value={flow.name} onChange={e => change({ ...flow, name: e.target.value })} /></label>
      <label>并发上限<input className="ui-input block w-20" type="number" min={1} max={8} value={flow.parallel} onChange={e => change({ ...flow, parallel: Number(e.target.value) })} /></label>
      <label>失败策略<select className="ui-input block" value={flow.failure} onChange={e => change({ ...flow, failure: e.target.value === 'stop' ? 'stop' : 'continue' })}>
        <option value="stop">遇错即停</option><option value="continue">继续独立步骤</option>
      </select></label>
    </div>
    {!choices.length && <p className="text-tone-warn">请先在当前项目或同组项目保存运行配置，并处理配置版本冲突。</p>}
    {flow.steps.map((step, i) => {
      const selected = choices.findIndex(c => c.project === (step.project || project) && c.profile === step.profile)
      const service = choices[selected]?.kind === 'service'
      const linked = flow.steps.some(s => s.needs?.includes(step.key))
      const needs = step.needs ?? []
      return <fieldset key={i} className="grid min-w-0 gap-2 rounded-lg border border-hairline-soft p-3">
        <div className="flex flex-wrap gap-2">
          <input className="ui-input w-32" aria-label="步骤名称" value={step.key} onChange={e => patch(i, { key: e.target.value })} />
          <select className="ui-input min-w-0 flex-1" aria-label="运行配置" value={selected} onChange={e => {
            const c = choices[Number(e.target.value)]
            if (c) patch(i, {
              project: c.project === project ? '' : c.project, profile: c.profile,
              ready_seconds: c.kind === 'service' ? 30 : undefined, cleanup: false,
              outputs: c.kind === 'task' ? step.outputs : undefined, retries: 0, idempotent: false,
            })
          }}>
            <option value={-1} disabled>{step.profile ? '引用失效，请重新选择' : '选择运行配置'}</option>
            {choices.map((c, index) => <option key={index} value={index}>{c.kind === 'service' ? '服务' : '任务'} · {c.project_name} / {c.name} · {c.version.slice(0, 8)}</option>)}
          </select>
          <button className="ui-btn" type="button" disabled={linked} title={linked ? '先解除后继依赖' : undefined}
            onClick={() => change({ ...flow, steps: flow.steps.filter((_, index) => i !== index) })}>移除</button>
        </div>
        {flow.steps.length > 1 && <div className="flex flex-wrap gap-3">等待完成
          {flow.steps.map((s, j) => i !== j && <label key={j}>
            <input type="checkbox" checked={needs.includes(s.key)} onChange={e => patch(i, {
              needs: e.target.checked ? [...needs, s.key] : needs.filter(k => k !== s.key),
            })} /> {s.key}
          </label>)}
        </div>}
        {service ? <div className="grid gap-2">
          <p className="text-xs text-muted">请先通过运行配置登记本机服务。{choices[selected].port ? '检查本机 TCP 端口 ' + choices[selected].port : '请先为服务配置端口。'} 已有服务始终保留。</p>
          <label>等待就绪（秒） <input type="number" min={1} max={300} className="ui-input w-20" value={step.ready_seconds ?? ''}
            onChange={e => patch(i, { ready_seconds: Number(e.target.value) })} /></label>
          <label><input type="checkbox" checked={!!step.cleanup} onChange={e => patch(i, { cleanup: e.target.checked })} /> 流程结束后停止本次启动的服务（取消或就绪失败时始终停止）</label>
        </div> : <label>产物文件（相对工作目录，每行一个）
          <textarea className="ui-input h-14 w-full" value={step.outputs?.join('\n') ?? ''} onChange={e => patch(i, { outputs: e.target.value.split('\n') })} />
        </label>}
        <div className="flex flex-wrap items-center gap-3">
          {!service && <label><input type="checkbox" checked={!!step.idempotent} onChange={e => patch(i, { idempotent: e.target.checked, retries: 0 })} /> 可幂等重试</label>}
          {!service && step.idempotent && <label>退出码 75 最多重试 <input className="ui-input w-16" type="number" min={0} max={3} value={step.retries ?? 0}
            onChange={e => patch(i, { retries: Number(e.target.value) })} /> 次</label>}
          {flow.failure === 'continue' && <label><input type="checkbox" checked={!!step.stop} onChange={e => patch(i, { stop: e.target.checked })} /> 此步失败停止全流程</label>}
        </div>
      </fieldset>
    })}
    <button type="button" className="ui-btn" disabled={flow.steps.length >= 32} onClick={add}>添加步骤</button>
    <p className="text-xs text-muted">续办仅复用前置文件和产物均已声明且核对一致的成功步骤。每个文件最多 64 MiB。</p>
  </div>
}

/** 接收 preview（设备预检），返回按依赖层次展示的实际执行范围。参数边界、变量来源及重跑范围都须在批准前可见。 */
function Review({ preview }: { preview: Preview }) {
  const flow = preview.definition
  return <div className="grid gap-3 break-all">
    <strong>{flow.name} · 最多并发 {flow.parallel} · {flow.failure === 'stop' ? '遇错即停' : '继续独立步骤'}</strong>
    <p>请确认信任下列项目和程序。批准三分钟内仅有效一次。取消时仅停止本次启动的任务，保留已有文件。</p>
    {preview.layers.map((keys, i) => <div key={i} className="grid gap-2">
      <strong>依赖层 {i + 1}</strong>
      {keys.map(key => {
        const task = preview.tasks[key]
        const step = flow.steps.find(s => s.key === key)!
        const choice = preview.choices[key]
        const service = preview.services && Object.prototype.hasOwnProperty.call(preview.services, key) ? preview.services[key] : undefined
        return <div key={key} className="grid gap-1 rounded-lg border border-hairline-soft p-3">
          <strong>{service ? (service.existing ? '复用并检查' : '启动并检查') : preview.reuse[key] === true ? '复用' : '将执行'} · {key} · {choice.project_name} · {choice.version.slice(0, 10)}</strong>
          <span>依赖 {step.needs?.join('、') || '无'} · {service ? '等待就绪 ' + step.ready_seconds + ' 秒' : '临时失败重试 ' + (step.retries ?? 0) + ' 次'} {step.stop && '· 失败停止全流程'}</span>
          <ProfileSummary value={task.definition} />
          <ProfileScope data={task} />
          {service ? <span>本机服务 {service.name} · {service.existing ? '保留原实例' : step.cleanup ? '结束后停止本次实例' : '就绪后默认保留，取消或就绪失败时停止'} · 环境由服务管理</span>
            : <span>核对产物 {step.outputs?.join('、') || '无'}</span>}
        </div>
      })}
    </div>)}
  </div>
}

/** 接收项目、命令执行能力及选中运行的回调，返回工作流入口。关闭弹窗即卸载编辑状态，后台执行仍由本机调度器持有。 */
export function TaskFlows(props: Props) {
  const [open, setOpen] = useState(false)
  return <div className="border-b border-hairline-soft p-3">
    <button className="ui-btn w-full" type="button" onClick={() => setOpen(true)}>工作流与执行记录</button>
    {open && <FlowDialog {...props} close={() => setOpen(false)} />}
  </div>
}

/** 接收项目上下文及关闭回调，返回列表、编辑与批准三种视图。读失败保留草稿，执行失败只允许用户重新预检。 */
export function FlowDialog({ project, enabled, select, close }: Props & { close: () => void }) {
  const path = '/api/projects-hub/' + encodeURIComponent(project) + '/workflows'
  const [data, setData] = useState<Catalog>()
  const [draft, setDraft] = useState<{ item: Item; flow: Flow; remove?: boolean }>()
  const [setup, setSetup] = useState<{ scope: Scope; flow: Flow; versions: string }>()
  const [target, setTarget] = useState<{ key: string; choice: Choice }>()
  const [review, setReview] = useState<{ scope: Scope; preview: Preview }>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [readError, setReadError] = useState('')
  const pending = useRef(false)
  const seq = useRef(0)
  const isCurrent = useExecutionScope(project, enabled)
  const page = useResourceWindow()
  // 权限或窗口周期变化时销毁整个运行输入和批准，不能把多步骤的临时变量带到下一次授权中。定义草稿独立保留。
  useLayoutEffect(() => {
    setTarget(undefined)
    setSetup(undefined)
    setReview(undefined)
  }, [project, enabled, page.visibility])

  // 同步可在任意步骤编辑或预检请求期间改变同组配置。核对设置时冻结的版本或服务端实际预览，避免新名称配上旧输入。
  useLayoutEffect(() => {
    const scope = setup?.scope ?? review?.scope
    const flow = setup?.flow ?? review?.preview.definition
    if (!scope || !flow || !data) return
    const heads = data.items.find(item => item.id === scope.id)?.heads
    const versions = setup?.versions ?? workflowInputsKey(project, flow, Object.values(review?.preview.choices ?? {}))
    if (heads?.length !== 1 || heads[0] !== scope.version || versions !== workflowInputsKey(project, flow, data.choices)) {
      setTarget(undefined)
      setSetup(undefined)
      setReview(undefined)
      setError('工作流或引用配置已变化，请重新选择并核对本机输入')
    }
  }, [project, data, setup, review])

  /** 无参数，只采纳最后一次读取，返回异步完成信号。失败提示重新读取，刷新不改写定义草稿。 */
  const load = useCallback(async () => {
    const n = ++seq.current
    try {
      const result = await api<Catalog>(path, { cache: 'no-store' })
      if (n === seq.current) { setData(result); setReadError('') }
    } catch (cause) {
      if (n === seq.current) setReadError(cause instanceof Error ? cause.message : '无法读取工作流')
    }
  }, [path])
  useEffect(() => { void load(); return () => { seq.current++ } }, [load])
  useLiveEvent(event => { if (event.type === 'projects.changed' || event.type === 'reset') void load() })
  // 上次读取完成后再计时，慢连接下不并发堆积轮询请求。
  useEffect(() => {
    if (!data?.runs.some(run => run.active)) return
    const timer = window.setTimeout(() => void load(), 1500)
    return () => window.clearTimeout(timer)
  }, [data, load])

  /** 接收 work（单次写入或预检），异步完成后刷新，无自动重试。互斥标志覆盖连续点击和响应丢失。 */
  async function perform(work: () => Promise<void>) {
    if (pending.current) return
    pending.current = true
    setBusy(true)
    setError('')
    try { await work() } catch (cause) {
      setError(cause instanceof Error ? cause.message : '请求失败，请核对执行记录')
    } finally {
      pending.current = false
      setBusy(false)
      void load()
    }
  }

  /** 接收 item（版本集合，可空），初始化草稿，无返回值。保留全部当前父版本，合并时由用户确认最终草稿。 */
  function edit(item: Item = { id: crypto.randomUUID(), heads: [], versions: [] }) {
    const current = item.versions.find(v => item.heads.includes(v.id) && v.flow)
    const initial = current?.flow ?? item.versions.find(v => v.flow)?.flow
    setError('')
    setDraft({ item, flow: initial ?? { name: '', parallel: 2, failure: 'stop', steps: [] } })
  }

  /** 无参数，按冻结基线保存或移除。网络和版本冲突由操作入口提示，草稿保持可编辑。 */
  async function save() {
    if (!draft) return
    const { item, flow, remove } = draft
    const steps = flow.steps.map(step => ({ ...step, outputs: step.outputs?.map(file => file.trim()).filter(Boolean) }))
    await api(path, { method: 'PUT', body: JSON.stringify({
      id: item.id, parents: item.heads, remove: !!remove, flow: remove ? null : { ...flow, steps },
    }) })
    setDraft(undefined)
  }

  /** 接收 scope（所选版本和可选来源）、token（单次批准），返回异步完成信号。发送前移除旧批准，缺失回执需人工核对。 */
  async function launch(scope: Scope, token?: string) {
    if (!isCurrent() || !page.isCurrent()) return
    setReview(undefined)
    const response = await api<{ preview?: Preview; run?: string }>(path + '/launch', {
      method: 'POST', body: JSON.stringify({ ...scope, token }), timeoutMs: 30000,
    })
    if (!isCurrent() || !page.isCurrent()) return
    if (!token && response.preview) {
      setSetup(undefined)
      setReview({ scope, preview: response.preview })
    }
    else if (!response.run) throw new Error('没有收到执行回执，请刷新记录后核对')
  }

  /** 无参数，退出当前操作或关闭窗口，无返回值。提交中禁用退出，避免误认为关闭窗口能取消作业。 */
  function back() {
    if (busy) return
    if (!draft && !review && !setup) close()
    setSetup(undefined)
    setReview(undefined)
    setDraft(undefined)
    setError('')
  }

  /** 接收 scope（用户选择的流程版本及续办来源），冻结步骤清单并打开本机设置，无返回值。旧版本只能查看。 */
  function configure(scope: Scope) {
    if (!isCurrent() || !page.isCurrent() || !data) return
    // 丢失启动回执的命令可能仍在执行。禁止从该记录收集新输入，服务端还会独立复核，旧版宿主也不会自动重跑。
    if (scope.previous && data.runs.some(run => run.id === scope.previous && run.resume_blocked)) {
      setError('缺少启动回执，不能从此记录续办。请先核对本机进程和产物。')
      return
    }
    const item = data?.items.find((candidate) => candidate.id === scope.id)
    const flow = item?.versions.find((row) => row.id === scope.version)?.flow
    if (!flow || item?.heads.length !== 1 || item.heads[0] !== scope.version) {
      setError('工作流已移除、存在分支或版本变化，请重新选择')
      return
    }
    setError('')
    setSetup({ scope, flow, versions: workflowInputsKey(project, flow, data.choices) })
  }

  // 每次只挂载一个弹窗，防止隐藏的密码输入框继续保留上一步的临时内容。
  if (enabled && setup && target) return <ProfileInputs project={target.choice.project} id={target.choice.profile} version={target.choice.version}
    busy={busy} issue="" close={() => setTarget(undefined)} preview={(options) => {
      setSetup({ ...setup, scope: { ...setup.scope, inputs: { ...setup.scope.inputs, [target.key]: options } } })
      setTarget(undefined)
    }} />

  return <Dialog title={setup ? '本次工作流输入' : draft ? '编辑工作流' : review ? '核对本机执行范围' : '项目工作流'} wide="xl" onClose={back}
    description="定义和版本随项目同步，批准和运行记录仅保留在执行设备。"
    footer={<>
      {draft && !!draft.item.heads.length && <button type="button" className="ui-btn mr-auto" disabled={busy}
        onClick={() => setDraft({ ...draft, remove: !draft.remove })}>{draft.remove ? '返回编辑' : '移除工作流'}</button>}
      <button type="button" className="ui-btn" disabled={busy} onClick={back}>{draft || review || setup ? '取消' : '关闭'}</button>
      {draft && <button type="button" className="ui-btn ui-btn-primary" disabled={busy} onClick={() => void perform(save)}>
        {draft.remove ? '确认移除' : draft.item.heads.length > 1 ? '合并为当前草稿' : '保存工作流'}</button>}
      {setup && <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !enabled}
        onClick={() => void perform(() => launch(setup.scope))}>核对全部步骤</button>}
      {review && <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !enabled}
        onClick={() => void perform(() => launch(review.scope, review.preview.token))}>确认运行一次</button>}
    </>}>
    <div className="grid gap-3 text-[13px]">
      {error && <Notice tone="error">{error}</Notice>}
      {readError && <Notice tone="error">{readError} <button className="ui-btn" onClick={() => void load()}>重新读取</button></Notice>}
      {setup ? <>
        <strong>{setup.flow.name}</strong>
        <p className="text-muted">默认使用每个项目的绑定目录和本机变量。可为单个短任务选择其他工作树或输入一次性变量。服务由本机服务管理。</p>
        {setup.flow.steps.map((step) => {
          const choice = data?.choices.find((entry) => entry.project === (step.project || project) && entry.profile === step.profile)
          const selected = setup.scope.inputs && Object.prototype.hasOwnProperty.call(setup.scope.inputs, step.key) ? setup.scope.inputs[step.key] : undefined
          return <div key={step.key} className="grid gap-1 border-t border-hairline-soft py-2">
            <div className="flex flex-wrap items-center gap-2">
              <strong className="mr-auto">{step.key} · {choice ? choice.project_name + ' / ' + choice.name : '引用不可用'}</strong>
              {choice?.kind === 'task' && <button type="button" className="ui-btn" disabled={busy}
                onClick={() => setTarget({ key: step.key, choice })}>{selected ? '重新选择' : '工作树与输入'}</button>}
              {selected && <button type="button" className="ui-btn" disabled={busy} onClick={() => {
                const inputs = { ...setup.scope.inputs }
                delete inputs[step.key]
                setSetup({ ...setup, scope: { ...setup.scope, inputs } })
              }}>恢复默认</button>}
            </div>
            {selected && <span className="break-all text-xs text-muted">{selected.root} · 本次输入 {Object.keys(selected.temporary).length} 项</span>}
          </div>
        })}
      </> : draft ? <fieldset disabled={busy} className="grid min-w-0 gap-3">
        {draft.item.versions.length > 0 && <details open={draft.item.heads.length > 1}>
          <summary>当前分支与历史版本（{draft.item.versions.length}）</summary>
          {draft.item.versions.map(v => <div key={v.id} className="grid gap-1 border-b border-hairline-soft py-2">
            <span>{draft.item.heads.includes(v.id) ? '当前' : '历史'} · {v.id.slice(0, 10)} · {v.flow?.name ?? '移除决定'}</span>
            {v.flow && <>
              <pre className="whitespace-pre-wrap break-all text-xs">{JSON.stringify(v.flow, null, 2)}</pre>
              {!draft.remove && <button type="button" className="ui-btn justify-self-start" onClick={() => setDraft({ ...draft, flow: v.flow! })}>填入草稿</button>}
            </>}
          </div>)}
        </details>}
        {draft.remove ? <p>移除所有当前分支，保留版本历史。运行中的步骤不会被撤销，未启动的步骤会重新核对版本。</p>
          : <FlowFields project={project} choices={data?.choices ?? []} flow={draft.flow} change={flow => setDraft({ ...draft, flow })} />}
      </fieldset> : review ? <>
        {!!review.preview.differences?.length && <strong className="text-tone-warn">请重新核对 · {review.preview.differences.join('、')}</strong>}
        <Review preview={review.preview} />
      </> : <>
        <div className="flex items-center gap-2">
          <strong className="mr-auto">任务与服务编排</strong>
          <button type="button" className="ui-btn" disabled={busy} onClick={() => void load()}>刷新</button>
          <button type="button" className="ui-btn" disabled={busy || !data} onClick={() => edit()}>新建工作流</button>
        </div>
        {!enabled && <p>本机没有项目命令执行权限。</p>}
        {data?.items.length === 0 && <p className="text-muted">可将当前项目和同组项目的短任务和服务按依赖组合执行。</p>}
        {data?.items.map(item => {
          const current = item.versions.find(v => item.heads.includes(v.id) && v.flow)
          return <div key={item.id} className="flex items-center gap-2">
            <strong className="mr-auto">{current?.flow?.name ?? item.versions.find(v => v.flow)?.flow?.name ?? '未命名'}</strong>
            <button type="button" className="ui-btn" disabled={busy} onClick={() => edit(item)}>
              {item.heads.length > 1 ? '核对多个版本' : current ? '编辑与历史' : '已移除 · 恢复'}</button>
            {item.heads.length === 1 && current && <button type="button" className="ui-btn" disabled={busy || !enabled}
              onClick={() => configure({ id: item.id, version: current.id })}>预览执行</button>}
          </div>
        })}
        <strong className="border-t border-hairline-soft pt-3">本机最近执行</strong>
        {data?.runs.length === 0 && <span className="text-muted">暂无运行记录</span>}
        {data?.runs.map(run => <div key={run.id} className="grid gap-1 rounded-lg border border-hairline-soft p-3">
          <div className="flex flex-wrap items-center gap-2">
            <strong>{run.name} · {labels[run.state] ?? run.state}</strong>
            <span className="mr-auto text-xs text-muted">{new Date(run.at).toLocaleString()}</span>
            {run.finishing ? <span>正在收尾，等待服务回执</span> : run.active ? <button type="button" disabled={busy || !enabled} className="ui-btn"
              onClick={() => void perform(async () => { await api(path + '/' + encodeURIComponent(run.id) + '/cancel', { method: 'POST' }) })}>取消本次运行</button>
              : run.resume_blocked ? <span className="text-tone-warn">缺少启动回执，不能从此记录续办</span>
              : <button type="button" className="ui-btn" disabled={busy || !enabled}
                onClick={() => configure({ id: run.flow, version: run.version, previous: run.id })}>核对后续办</button>}
          </div>
          {Object.values(run.steps).map(s => <div key={s.key} className="flex flex-wrap items-center gap-2 text-xs">
            {/* 中断后可能只登记了上一次尝试。不能用零次或上一次计数断言命令未执行。 */}
            <span>{s.key} · {labels[s.state] ?? s.state}{s.state !== 'unknown' && <> · 尝试 {s.attempts} 次</>}</span>
            <span>{s.message}</span>{s.cleanup && <span>{s.cleanup}</span>}
            {s.run && (s.project === project ? <button type="button" disabled={!enabled} className="ui-btn" onClick={() => { select(s.run!); close() }}>查看命令</button>
              : <span>请到对应项目查看命令</span>)}
          </div>)}
        </div>)}
      </>}
    </div>
  </Dialog>
}
