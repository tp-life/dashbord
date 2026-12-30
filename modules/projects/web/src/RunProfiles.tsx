/** 项目运行配置编辑、并发版本核对与本机执行确认。编辑或收到同步事件均不启动任务。 */
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useExecutionScope } from './useExecutionScope'
import { useResourceWindow } from './useResourceVisibility'
import { ProfileInputs, ProfileScope } from './ProfileInputs'
import { Dialog, Notice } from './runtime'
import { scriptsApi, type HubProject, type ProfileGroup, type ProfilePreview, type ProfileRuntime, type RunProfile } from './api'

/** 长驻服务仅交给宿主提供的本机服务编辑器，禁止在能力缺席时自行维护进程。 */
interface Props {
  project: HubProject
  groups: ProfileGroup[]
  enabled: boolean
  onRunLocal?: (input: { name: string; command: string; dir: string }) => void
  onSelect: (run: string) => void
  reload: () => Promise<void>
}

/** 草稿冻结打开时的父版本，后台刷新不能替换用户正在编辑的基线。 */
interface Draft {
  group: ProfileGroup
  value: RunProfile
  env: string
  files: string
  codes: string
}

const initial: RunProfile = { name: '', program: '', kind: 'task', dir: '.', timeout: 600, success: [0] }

/** 接收 value（待复用的版本）和 group（版本集合），返回分离的文本草稿，避免不同版本间混用变量或退出策略。 */
function draftFor(value: RunProfile, group: ProfileGroup): Draft {
  return { group, value, env: value.env?.map((name) => value.refs && Object.prototype.hasOwnProperty.call(value.refs, name) ? name + '←' + value.refs[name] : name).join(', ') ?? '', files: value.files?.join('\n') ?? '', codes: value.success?.join(', ') ?? '0' }
}

/** 将 text（以逗号或空白分隔的名字）解析成字符串数组，无错误。字段业务约束交由服务端统一校验。 */
function splitNames(text: string) {
  return text.trim() ? text.trim().split(/[\s,，]+/) : []
}

/** 接收 draft（编辑中的配置），返回用于保存的完整定义。无效数字在请求前报错，避免空字符串意外转成成功退出码。 */
function definition(draft: Draft): RunProfile {
  const { value } = draft
  const files = draft.files.split('\n').map((file) => file.trim()).filter(Boolean)
  const base = { name: value.name.trim(), kind: value.kind, program: value.program.trim(), dir: value.dir.trim(), args: value.args, port: value.port, files }
  if (value.kind === 'service') return base
  const codes = splitNames(draft.codes)
  if (!codes.length || codes.some((item) => !/^[0-9]{1,3}$/.test(item))) throw new Error('请填写有效的成功退出码')
  // 引用只允许名称，禁止把常见的 KEY=明文 赋值语法误保存到便携历史。
  const refs = new Map<string, string>()
  const env = splitNames(draft.env).map((item) => {
    if (!/^[A-Za-z_][A-Za-z0-9_]*(?:(?:←|<-)[A-Za-z_][A-Za-z0-9_]*)?$/.test(item)) throw new Error('请填写变量名或 目标名<-引用名，不能填写实际值')
    const [name, ref] = item.split(/←|<-/)
    if (ref) refs.set(name, ref)
    return name
  })
  return { ...base, timeout: value.timeout, success: codes.map(Number), env, refs: Object.fromEntries(refs), pattern: value.pattern }
}

/** 接收 value（已保存的定义），返回逐字段审核文本。参数采用 JSON 边界，空项、空格和引号均可辨认。 */
export function ProfileSummary({ value }: { value: RunProfile }) {
  return (
    <div className="grid gap-1 break-all text-xs">
      <strong>{value.name} · {value.kind === 'task' ? '短任务' : '常驻服务'}</strong>
      <code>{value.program} {JSON.stringify(value.args ?? [])}</code>
      <span>相对目录 {value.dir} · 端口 {value.port || '未指定'}</span>
      {!!value.files?.length && <span>前置文件 {value.files.join('、')}</span>}
      {value.kind === 'task' && <>
        <span>超时 {value.timeout} 秒 · 成功退出码 {value.success?.join('、')}</span>
        {!!value.env?.length && <span>变量 {value.env.join('、')} · 将隐藏原始输出</span>}
        {Object.entries(value.refs ?? {}).map(([name, ref]) => <span key={name}>{name} ← {ref}（执行设备解析）</span>)}
        {value.pattern && <code>匹配行 {value.pattern}</code>}
      </>}
    </div>
  )
}

/** 接收 draft（本机草稿）与 change（更新回调），返回编辑表单。保留空参数，切换托管模式时明确说明实际保存范围。 */
function ProfileFields({ draft, change }: { draft: Draft; change: (next: Draft) => void }) {
  const value = draft.value
  const args = value.args ?? []
  /** 接收 fields（定义局部字段），将新值合并到当前草稿，不直接写入后端，无返回值或异常。 */
  function patch(fields: Partial<RunProfile>) {
    change({ ...draft, value: { ...value, ...fields } })
  }
  return (
    <div className="grid gap-3 text-[13px]">
      <div className="grid grid-cols-2 gap-2">
        <label>名称<input className="ui-input w-full" value={value.name} onChange={(e) => patch({ name: e.target.value })} /></label>
        <label>运行方式<select className="ui-input w-full" value={value.kind} onChange={(e) => patch({ kind: e.target.value === 'task' ? 'task' : 'service', timeout: value.timeout ?? 600 })}>
          <option value="task">短任务</option><option value="service">常驻服务</option>
        </select></label>
        <label>程序名<input className="ui-input w-full" value={value.program} placeholder="例如 go" onChange={(e) => patch({ program: e.target.value })} /></label>
        <label>相对工作目录<input className="ui-input w-full" value={value.dir} onChange={(e) => patch({ dir: e.target.value })} /></label>
      </div>
      <div className="grid gap-1">
        <div className="flex items-center justify-between"><span>参数（按顺序逐项传递）</span>
          <button type="button" className="ui-btn" onClick={() => patch({ args: [...args, ''] })}>添加参数</button>
        </div>
        {args.map((arg, index) => <div key={index} className="flex gap-2">
          <input className="ui-input min-w-0 flex-1 font-mono" aria-label={'参数 ' + (index + 1)} value={arg}
            onChange={(e) => patch({ args: args.map((item, i) => i === index ? e.target.value : item) })} />
          <button type="button" className="ui-btn" onClick={() => patch({ args: args.filter((_, i) => i !== index) })}>移除</button>
        </div>)}
      </div>
      <label>前置文件（相对工作目录，每行一个）
        <textarea className="ui-input h-16 w-full" value={draft.files} onChange={(e) => change({ ...draft, files: e.target.value })} />
      </label>
      <label>端口（可选，检查空闲并传入 PORT）
        <input className="ui-input w-full" type="number" min={1024} max={65535} value={value.port || ''} onChange={(e) => patch({ port: Number(e.target.value) })} />
      </label>
      {value.kind === 'task' ? <>
        <div className="grid grid-cols-2 gap-2">
          <label>超时秒数<input type="number" className="ui-input w-full" min={1} max={86400} value={value.timeout ?? ''} onChange={(e) => patch({ timeout: Number(e.target.value) })} /></label>
          <label>成功退出码<input className="ui-input w-full" value={draft.codes} onChange={(e) => change({ ...draft, codes: e.target.value })} /></label>
        </div>
        <label>引用变量名（逗号分隔，可用 目标名&lt;-引用名，勿输入值）
          <input className="ui-input w-full" value={draft.env} onChange={(e) => change({ ...draft, env: e.target.value })} placeholder="例如 REGION, API_TOKEN<-DEV_TOKEN" />
        </label>
        {draft.env.trim() && <p className="text-tone-warn">变量由执行设备解析。为保护凭据，引用变量时会隐藏子进程输出，请留空匹配规则。</p>}
        <label>输出匹配正则（可选，统计保留日志的匹配行数）
          <input className="ui-input w-full font-mono" value={value.pattern ?? ''} onChange={(e) => patch({ pattern: e.target.value })} />
        </label>
      </> : <p className="text-muted">常驻服务由本机服务管理。短任务的变量、超时、退出码和输出规则不随此模式保存，请在本机服务编辑器另行设置。</p>}
    </div>
  )
}

/** 接收 props（当前项目、版本列表、执行能力与宿主回调），返回配置入口和弹窗。失败保留草稿，执行重试需重新预览。 */
export function RunProfiles({ project, groups, enabled, onRunLocal, onSelect, reload }: Props) {
  const [draft, setDraft] = useState<Draft>()
  const [inputs, setInputs] = useState<{ id: string; version: string }>()
  const [preview, setPreview] = useState<{ id: string; data: ProfilePreview; runtime?: ProfileRuntime }>()
  const [removing, setRemoving] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const active = useRef(false)
  const mounted = useRef(true)
  const page = useResourceWindow()
  const binding = JSON.stringify([project.id, project.local_dir, project.updated_at, project.archived, !!onRunLocal])
  const isCurrent = useExecutionScope(binding, enabled && !!project.local_dir && !project.archived)
  // 仅撤销运行时输入和确认，不丢弃正在编辑的便携定义。切网或恢复窗口也须重新预览。
  useLayoutEffect(() => {
    setInputs(undefined)
    setPreview(undefined)
  }, [binding, enabled, page.visibility])
  // 只核对正在操作的配置。同步产生分支、删除或替换定义时，旧预检即使晚到也不能恢复确认按钮。
  useLayoutEffect(() => {
    const id = inputs?.id ?? preview?.id
    if (!id) return
    const group = groups.find(row => row.id === id)
    if (group?.heads.length !== 1 || group.heads[0] !== (inputs?.version ?? preview?.data.version)) {
      setInputs(undefined)
      setPreview(undefined)
      setError('运行配置已变化，请重新选择并核对本机输入')
    }
  }, [groups, inputs, preview])
  // 切换项目或设备绑定后，旧请求不能再打开新项目的服务编辑器或切换当前任务。
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])

  /** 接收 group（可选的已有配置），打开版本编辑器，无返回值。创建时即分配身份，保存回执丢失也能幂等重试。 */
  function edit(group?: ProfileGroup) {
    const current = group?.versions.find((item) => group.heads.includes(item.id) && item.definition)
    const previous = group?.versions.find((item) => item.definition)
    setDraft(draftFor(current?.definition ?? previous?.definition ?? initial, group ?? { id: crypto.randomUUID(), heads: [], versions: [] }))
    setError('')
    setRemoving(false)
  }

  /** 接收 work（一次异步用户操作），串行处理并刷新配置与运行列表，无返回值。请求失败只提示，不重发写操作。 */
  async function perform(work: () => Promise<void>) {
    if (active.current) return
    active.current = true
    setBusy(true)
    setError('')
    try {
      await work()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : '操作失败，请重新读取')
    } finally {
      active.current = false
      setBusy(false)
      if (mounted.current) void reload()
    }
  }

  /** 无参数，按草稿打开时的全部父版本提交变更。服务端拒绝过期版本时保留原稿，错误交给统一入口。 */
  async function save() {
    if (!draft) return
    await scriptsApi.saveProfile(project.id, draft.group.id, draft.group.heads, removing ? null : definition(draft))
    setDraft(undefined)
  }

  /** 接收 id（配置身份）、version（所选版本）、token（可选单次批准）及 runtime（单次设备输入）。返回异步操作结果，缺少托管入口或回执时报错。 */
  async function launch(id: string, version: string, token?: string, runtime?: ProfileRuntime) {
    if (!isCurrent() || !page.isCurrent()) return
    if (token) setPreview(undefined)
    const result = await scriptsApi.launchProfile(project.id, id, version, token, runtime)
    if (!isCurrent() || !page.isCurrent()) return
    if (result.preview) {
      setInputs(undefined)
      setPreview({ id, data: result.preview, runtime })
    }
    else if (result.run) onSelect(result.run.id)
    else if (result.service && onRunLocal) onRunLocal(result.service)
    else throw new Error('本机托管能力不可用或执行回执缺失')
  }

  const issue = error && <Notice tone="error">{error}</Notice>
  return (
    <div className="grid gap-2 border-b border-hairline-soft p-3 text-[13px]">
      <div className="flex items-center justify-between"><strong>运行配置</strong>
        <button type="button" className="ui-btn h-7" onClick={() => edit()} disabled={busy}>新建配置</button>
      </div>
      {!draft && !preview && !inputs && issue}
      {groups.map((group) => {
        const current = group.versions.filter((item) => group.heads.includes(item.id))
        const item = current.find((row) => row.definition)
        const value = item?.definition
        const name = value?.name ?? group.versions.find((row) => row.definition)?.definition?.name ?? '未命名'
        const service = value?.kind === 'service'
        const reason = project.archived ? '已归档项目不能运行' : !project.local_dir ? '请先绑定本机目录' : !enabled ? '本机无执行权限' : service && !onRunLocal ? '本机服务托管不可用' : ''
        return (
          <div key={group.id} className="grid gap-1">
            <div className="flex items-center gap-2">
              <button type="button" className="min-w-0 flex-1 truncate text-left" title="编辑与版本历史" disabled={busy} onClick={() => edit(group)}>{name}</button>
              {current.length > 1 ? <button type="button" className="ui-btn text-tone-warn" onClick={() => edit(group)}>核对 {current.length} 个版本</button>
                : value && item ? <button type="button" disabled={busy || !!reason} className="ui-btn" onClick={() => {
                  if (service) void perform(() => launch(group.id, item.id))
                  else { setError(''); setInputs({ id: group.id, version: item.id }) }
                }}>{service ? '交给本机服务' : '预览运行'}</button>
                  : <button type="button" className="ui-btn" onClick={() => edit(group)}>已移除 · 恢复</button>}
            </div>
            {reason && value && <span className="text-xs text-muted">{reason}</span>}
          </div>
        )
      })}
      {draft && (
        <Dialog title={removing ? '确认移除运行配置' : '编辑运行配置'} wide="xl" onClose={() => { if (!busy) { setDraft(undefined); setError('') } }}
          description="定义和版本历史会同步。请勿填写明文凭据或本机绝对路径。保存后不会自动执行。"
          footer={<>
            {draft.group.heads.length > 0 && <button type="button" className="ui-btn mr-auto" disabled={busy} onClick={() => setRemoving(!removing)}>{removing ? '返回编辑' : '移除配置'}</button>}
            <button type="button" className="ui-btn" disabled={busy} onClick={() => { setDraft(undefined); setError('') }}>取消</button>
            <button type="button" className="ui-btn ui-btn-primary" disabled={busy} onClick={() => void perform(save)}>{removing ? '确认移除' : draft.group.heads.length > 1 ? '合并为当前草稿' : '保存配置'}</button>
          </>}>
          <div className="grid gap-3">
            {issue}
            {draft.group.versions.length > 0 && <details open={draft.group.heads.length > 1}>
              <summary>核对当前分支与历史版本（{draft.group.versions.length}）</summary>
              {draft.group.versions.map((version) => <div key={version.id} className="grid gap-1 border-b border-hairline-soft py-2">
                <span className="text-xs text-muted">{draft.group.heads.includes(version.id) ? '当前' : '历史'} · {version.id.slice(0, 10)}</span>
                {version.definition ? <><ProfileSummary value={version.definition} />
                  {!removing && <button type="button" className="ui-btn justify-self-start" onClick={() => setDraft(draftFor(version.definition!, draft.group))}>填入草稿</button>}</> : '移除决定'}
              </div>)}
            </details>}
            {removing ? <p>将移除该配置的所有当前分支，保留历史版本。已运行的命令与托管服务不受影响。</p> : <ProfileFields draft={draft} change={setDraft} />}
          </div>
        </Dialog>
      )}
      {enabled && inputs && <ProfileInputs project={project.id} {...inputs} busy={busy} issue={error}
        close={() => { setInputs(undefined); setError('') }}
        preview={(runtime) => void perform(() => launch(inputs.id, inputs.version, undefined, runtime))} />}
      {enabled && preview && <Dialog title="核对本机执行范围" onClose={() => setPreview(undefined)}
        description="请先确认信任项目和程序。批准仅限当前设备、本次版本和目录，三分钟内有效。"
        footer={<>
          <button type="button" className="ui-btn" onClick={() => setPreview(undefined)}>取消</button>
          <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !enabled || (preview.data.definition.kind === 'service' && !onRunLocal)}
            onClick={() => void perform(() => launch(preview.id, preview.data.version, preview.data.token, preview.runtime))}>
            {preview.data.definition.kind === 'service' ? '打开本机服务编辑器' : '确认运行一次'}
          </button>
        </>}>
        <div className="grid gap-2 break-all text-[13px]">
          <ProfileSummary value={preview.data.definition} />
          <ProfileScope data={preview.data} />
        </div>
      </Dialog>}
    </div>
  )
}
