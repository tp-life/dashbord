/** 变更页的本机 Git 进度与操作复核。刷新仅查询当前状态，所有修改均由用户针对最新预览单独确认。 */
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { useGitWriteAccess } from './useGitWriteAccess'
import { useResourceSuspension } from './useResourceVisibility'
import { projectsApi, type Commit, type GitRef, type GitStatus, type HubProject } from './api'

const operations = {
  merge: '合并', rebase: '变基', 'cherry-pick': '摘取提交', revert: '反做提交',
}
const steps = { start: '开始', continue: '继续', skip: '跳过当前提交', abort: '中止' }
const explanations = {
  merge: '把所选分支或提交合入当前分支，能快进时直接快进。',
  rebase: '把当前分支的独有提交按顺序重放到目标之上，会改写提交号。',
  'cherry-pick': '将选中提交的改动应用到当前分支并创建提交。',
  revert: '在当前分支创建一笔抵消所选提交的改动，原提交仍在历史中。',
}
type Kind = keyof typeof operations
type Step = keyof typeof steps
type Choice = { kind: Kind; action: Step; target?: string; ref?: string; mainline?: number }
type Progress = {
  kind: Kind | ''; blocked?: string; branch: string; head: string; original?: string; target?: string
  step?: string; total?: string; controls: Exclude<Step, 'start'>[]; conflicts: string[]; changed: string[]
  staged: number; unstaged: number; untracked: number
}
type Plan = {
  token: string; state: Progress; subject: string; summary: string; base: string; overlap: string[]
  replayed: number; published: number; backups: number
}
type Result = {
  state: Progress; finished: boolean; note: string; recovery: string[]; backups: number
  status?: GitStatus | null; project: HubProject
}
type Props = {
  project: HubProject
  status: GitStatus
  writable: boolean
  disabled: boolean
  changed: (reply?: Result) => void
  select: (path: string) => void
}

/** 接收 ref（本机 Git 引用），返回用于再次核对的完整分支名。标签不进入选择列表，无异常。 */
function fullRef(ref: GitRef) {
  return (ref.kind === 'remote' ? 'refs/remotes/' : 'refs/heads/') + ref.name
}

/** 接收 Props（项目、当前状态、写权限、互斥标志、刷新和定位冲突回调），返回操作进度及二次确认弹窗。
 * 操作回执不明确时清除旧批准并刷新。只有仍处于相同工作树的组件才处理晚到回包。
 */
export function SequencePanel({ project, status, writable, disabled, changed, select }: Props) {
  const url = '/api/projects-hub/' + encodeURIComponent(project.id) + '/git/sequence'
  const [state, setState] = useState<Progress>()
  const [reload, setReload] = useState(0)
  const [open, setOpen] = useState(false)
  const [kind, setKind] = useState<Kind>('merge')
  const [refs, setRefs] = useState<GitRef[]>([])
  const [log, setLog] = useState<Commit[]>([])
  const [ref, setRef] = useState('')
  const [target, setTarget] = useState('')
  const [mainline, setMainline] = useState('')
  const [preview, setPreview] = useState<{ command: Choice; plan: Plan }>()
  const [ack, setAck] = useState(false)
  const [readingError, setReadingError] = useState('')
  const [error, setError] = useState('')
  const [outcome, setOutcome] = useState('')
  const [busy, setBusy] = useState(false)
  const writing = useRef(false)
  const alive = useRef(false)
  const sequence = useRef(0)
  const single = kind === 'cherry-pick' || kind === 'revert'
  const active = state?.kind
  const choice = preview?.command
  const plan = preview?.plan
  const access = useGitWriteAccess(project)
  // 失去可见性后不能沿用旧确认。保留用户输入，重新读取 Git 进度，已经发送的写入不自动回滚。
  useResourceSuspension(() => {
    setPreview(undefined)
    setAck(false)
    if (preview || writing.current) setError('请核对本机操作进度和恢复点，再重新预览')
  })

  useEffect(() => {
    alive.current = true
    return () => { alive.current = false }
  }, [])

  useEffect(() => {
    const ctl = new AbortController()
    const id = ++sequence.current
    /** 无参数，返回进度读取的异步结果。新状态、手动刷新或写操作会让旧查询失效。 */
    async function read() {
      try {
        const result = await api<Progress>(url, { signal: ctl.signal, cache: 'no-store' })
        if (ctl.signal.aborted || id !== sequence.current) return
        setState(result)
        setReadingError('')
      } catch (reason) {
        if (ctl.signal.aborted || id !== sequence.current) return
        setState(undefined)
        setReadingError(reason instanceof Error ? reason.message : '无法核对 Git 进度')
      }
    }
    void read()
    return () => ctl.abort()
  }, [url, status, reload])

  useEffect(() => {
    if (!open || preview) return
    const ctl = new AbortController()
    /** 无参数，返回候选列表的异步结果。候选获取失败仍允许输入完整提交号，执行以服务端核验为准。 */
    async function candidates() {
      try {
        const [branches, commits] = await Promise.all([
          projectsApi.refs(project.id, ctl.signal), projectsApi.log(project.id, { limit: 60 }, ctl.signal),
        ])
        if (ctl.signal.aborted) return
        setRefs(branches.filter(item => item.kind !== 'tag'))
        setLog(commits)
      } catch {
        if (!ctl.signal.aborted) setError('候选列表读取失败，可直接输入完整提交号')
      }
    }
    void candidates()
    return () => ctl.abort()
  }, [project.id, open, preview])

  /** 无参数，关闭并清空本次授权，无返回值。提交期间保留弹窗，避免误以为关闭就能取消已送达的命令。 */
  function dismiss() {
    if (writing.current) return
    setOpen(false)
    setPreview(undefined)
    setError('')
    setAck(false)
  }

  /** 接收 command（一次固定操作），返回复核结果。确认只发送已展示过的参数，失败时不自动重跑。 */
  async function request(command: Choice) {
    if (!writable || !access.isCurrent() || disabled || writing.current || (preview && !ack)) return
    writing.current = true
    setBusy(true)
    setError('')
    setOutcome('')
    try {
      if (!preview) {
        const data = await api<Plan>(url + '/preview', { method: 'POST', body: JSON.stringify(command), timeoutMs: 25000 })
        if (!alive.current || !access.isCurrent()) return
        setPreview({ command, plan: data })
        setAck(false)
        return
      }
      ++sequence.current
      const reply = await api<Result>(url, {
        method: 'POST', body: JSON.stringify({ ...preview.command, token: preview.plan.token }), timeoutMs: 95000,
      })
      if (!alive.current || !access.isCurrent()) return
      if (reply.project.id !== project.id) throw new Error('项目回执不匹配，请刷新')
      setState(reply.state)
      setOpen(false)
      setPreview(undefined)
      setRef('')
      setTarget('')
      setMainline('')
      setOutcome((reply.note || (reply.finished ? '本次操作已完成。' : '操作尚未结束，请核对下方进度。')) +
        (reply.backups ? ' 已保留 ' + reply.backups + ' 份文件，可从本机恢复列表查看。' : '') +
        ' 操作前提交已保留在「历史与恢复」。')
      changed(reply)
    } catch (reason) {
      if (!alive.current || !access.isCurrent()) return
      const message = reason instanceof Error ? reason.message : '请求未确认'
      setError(message + (preview ? '。请先核对工作树和恢复点。' : ''))
      if (preview) {
        setPreview(undefined)
        setOpen(false)
        changed()
      }
      setReload(n => n + 1)
    } finally {
      writing.current = false
      if (alive.current && !access.isCurrent()) setReload(n => n + 1)
      if (alive.current) setBusy(false)
    }
  }

  /** 无参数，根据当前候选构建只读预览请求，无返回值。主线编号只允许在摘取或反做合并提交时指定。 */
  function start() {
    void request({ action: 'start', kind, target: target.trim(), ref, mainline: single && mainline ? Number(mainline) : 0 })
  }

  return <section className="ui-card space-y-2 p-3 text-sm">
    <div className="flex flex-wrap items-center gap-2">
      <strong>{active ? operations[active] + '进行中' : '合并与提交操作'}</strong>
      {state && <span className="break-all font-mono text-xs text-muted">{state.branch || '游离 HEAD'} · {state.head.slice(0, 12) || '无提交'}</span>}
      {state?.step && <span className="text-xs">{state.step} / {state.total}</span>}
      <button type="button" className="ui-btn ui-btn-ghost ml-auto text-xs" disabled={busy}
        onClick={() => { setReload(n => n + 1); setError('') }}>刷新进度</button>
      {writable && state && !active && !state.blocked && <button type="button" className="ui-btn text-xs"
        disabled={busy || disabled || !state.head || !state.branch || !!state.changed.length}
        onClick={() => { setError(''); setOpen(true) }}>选择操作</button>}
    </div>
    {writable && state && !active && !state.blocked && (!state.head || !state.branch || !!state.changed.length) &&
      <p className="text-xs text-muted">新操作需要已有提交的本地分支和干净工作树。请先提交或储藏改动。</p>}
    {readingError && <Notice tone="error">{readingError}</Notice>}
    {outcome && <p role="status" className="whitespace-pre-wrap break-all text-xs">{outcome}</p>}
    {error && !open && !preview && <Notice tone="error">{error}</Notice>}
    {state?.blocked && <Notice tone="error">{state.blocked}</Notice>}
    {state && active && <>
      <p className="break-all text-xs">起点 {state.original} · 目标 {state.target}</p>
      {state.conflicts.length > 0 && <>
        <p>{writable ? '请在本机编辑文件消除冲突，核对后逐个暂存。' : ''}下方路径可定位到文件差异。</p>
        <div className="max-h-40 overflow-auto">{state.conflicts.map(path =>
          <button type="button" className="block break-all py-1 text-left font-mono text-xs text-tone-info"
            key={path} onClick={() => select(path)}>{path}</button>)}</div>
      </>}
      {!!state.untracked && <p>{state.untracked} 个未跟踪文件。{writable && '请先移开文件，再刷新进度。'}</p>}
      {!!state.unstaged && <p>仍有 {state.unstaged} 个文件含未暂存改动。{writable && '请核对后再继续。'}</p>}
      {writable && <div className="flex flex-wrap gap-2">{state.controls.map(action =>
        <button type="button" className={'ui-btn ' + (action === 'continue' ? 'ui-btn-primary' : '')} key={action}
          disabled={disabled || busy} onClick={() => void request({ kind: active, action })}>{steps[action]}</button>)}</div>}
    </>}
    {writable && (open || preview) && <Dialog title={choice ? steps[choice.action] + ' · ' + operations[choice.kind] : '选择操作和目标'}
      description={project.name} onClose={dismiss} footer={<>
        <button type="button" className="ui-btn" onClick={dismiss} disabled={busy}>取消</button>
        {choice?.action === 'start' && <button type="button" className="ui-btn" disabled={busy} onClick={() => setPreview(undefined)}>返回修改</button>}
        <button type="button" className="ui-btn ui-btn-primary"
          disabled={busy || disabled || (choice ? !ack : !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(target.trim()))}
          onClick={() => choice ? void request(choice) : start()}>{busy ? '处理中…' : choice ? '确认执行' : '预览影响'}</button>
      </>}>
      <div className="space-y-3 break-all text-sm">
        {error && <Notice tone="error">{error}</Notice>}
        {choice && plan ? <>
          <p>当前工作树 · {project.local_dir}</p>
          <p>当前分支 · {plan.state.branch} · <code>{plan.state.head}</code></p>
          {choice.action === 'start' ? <>
            <p>{explanations[choice.kind]}</p>
            <p>目标 · {choice.ref && choice.ref + ' · '}{plan.subject} · <code>{choice.target}</code></p>
            {!!choice.mainline && <p>主线父提交编号 · {choice.mainline}</p>}
            <p>比较基准 · <code>{plan.base}</code></p>
            {choice.kind === 'rebase' && <p className="text-tone-warn">当前分支独有 {plan.replayed} 个提交，其中 {plan.published} 个可从本机远端跟踪引用到达。未联网确认，重写可能影响协作者。</p>}
            <p>双方均改动 {plan.overlap.length} 个路径。实际冲突由 Git 执行时判定。</p>
            {!!plan.overlap.length && <pre className="max-h-32 overflow-auto rounded bg-surface-sunken p-2 text-xs">{plan.overlap.join('\n')}</pre>}
          </> : <>
            <p>原始提交 · {plan.state.original}</p>
            <p>操作目标 · {plan.state.target}</p>
            {choice.action === 'continue' ? <p>以已暂存的处理结果继续，采用 Git 当前的提交说明。后续步骤仍可能冲突。</p> :
              <p className="text-tone-warn">{choice.action === 'abort' ? '退出整个操作并尝试回到原状态。' : '放弃当前提交的改动并进入下一步。'}
                已编辑的内容可能被覆盖，将先保留 {plan.backups} 份本机文件副本。副本可能含敏感内容，请手动清理。</p>}
            {!!plan.state.changed.length && <pre className="max-h-36 overflow-auto text-xs">{plan.state.changed.join('\n')}</pre>}
          </>}
          {plan.summary && <pre className="max-h-48 overflow-auto rounded bg-surface-sunken p-2 text-xs">{plan.summary}</pre>}
          <label className="flex gap-2"><input type="checkbox" disabled={busy} checked={ack} onChange={e => setAck(e.target.checked)} />
            已核对目标和影响。操作前的提交将保留在本机恢复点。</label>
        </> : <fieldset disabled={busy} className="min-w-0 space-y-3">
          <select className="ui-input w-full" aria-label="Git 操作" value={kind} onChange={e => { setKind(e.target.value as Kind); setMainline('') }}>
            {(Object.keys(operations) as Kind[]).map(key => <option value={key} key={key}>{operations[key]} · {key}</option>)}
          </select>
          <p>{explanations[kind]}</p>
          <label className="block">选择分支或最近提交
            <select className="ui-input mt-1 w-full" value={ref || (log.some(row => row.sha === target) ? target : '')}
              onChange={e => {
                const value = e.target.value
                const branch = refs.find(item => fullRef(item) === value)
                setRef(branch ? value : '')
                setTarget(branch?.sha || value)
                setMainline('')
              }}>
              <option value="">输入完整提交号</option>
              <optgroup label="分支">{refs.map(item => <option key={fullRef(item)} value={fullRef(item)}>
                {item.kind === 'remote' ? '远端' : '本地'} · {item.name} · {item.sha.slice(0, 10)}
              </option>)}</optgroup>
              <optgroup label="当前分支最近提交">{log.map(item => <option key={item.sha} value={item.sha}>{item.sha.slice(0, 10)} · {item.subject}</option>)}</optgroup>
            </select>
          </label>
          <label className="block">目标提交号
            <input className="ui-input mt-1 w-full font-mono text-xs" value={target} onChange={e => { setRef(''); setTarget(e.target.value); setMainline('') }} />
          </label>
          {single && <label className="block">主线父提交编号（仅合并提交填写，从 1 开始）
            <input type="number" min={1} step={1} value={mainline} className="ui-input mt-1 w-full" onChange={e => setMainline(e.target.value)} />
          </label>}
        </fieldset>}
      </div>
    </Dialog>}
  </section>
}
