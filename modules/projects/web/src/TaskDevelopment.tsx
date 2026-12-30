/** 任务抽屉的研发关联。手工记录始终可用，读取本机或远端候选必须由用户主动发起。 */
import { useEffect, useRef, useState } from 'react'
import { ciApi, collabApi, projectsApi, type Task } from './api'
import { focusedDevelopment, type DevelopmentFocus, selectDevelopment, developmentKey, developmentKinds, developmentTarget, type DevelopmentKind } from './taskDevelopmentRefs'
import { TaskWorkspacePanel } from './TaskWorkspacePanel'

type Suggestion = { kind: DevelopmentKind; target: string; title: string; identity?: string; head?: string; branch?: string }

/** 接收 project（项目标识）、kind（候选类型）和 signal（取消信号），返回当前候选。平台停用、未绑定或请求失败时拒绝。 */
async function candidates(project: string, kind: DevelopmentKind, signal: AbortSignal): Promise<Suggestion[]> {
  if (kind === 'commit') {
    const rows = await projectsApi.log(project, { all: true, limit: 50 }, signal)
    return rows.map(row => ({ kind, target: row.sha, title: row.subject, head: row.sha }))
  }
  if (kind === 'review') {
    const reply = await collabApi.prs(project, 'all', signal, true)
    return (reply.prs ?? []).map(pr => ({
      kind, identity: reply.task_keys?.[pr.web_url], target: pr.web_url, title: '#' + pr.number + ' ' + pr.title + ' · ' + pr.state,
      head: pr.head_sha, branch: pr.source_branch,
    }))
  }
  if (kind === 'ci') {
    const reply = await ciApi.runs(project, { task_refs: true }, signal)
    if (reply.ci_unavailable) throw new Error(reply.ci_reason || '当前平台无法读取 CI，请手动添加链接')
    return (reply.runs ?? []).map(run => ({
      kind, identity: reply.task_keys?.[run.html_url], target: run.html_url, title: run.name + ' #' + run.run_number + ' · ' + (run.conclusion || run.status),
      head: run.head_sha, branch: run.head_branch,
    }))
  }
  return []
}

/** 接收 task（任务版本）、project（所属项目）、value（已选目标）、focus（可选研发定位）及 change（写入表单回调），返回可折叠的关联区。
 * 候选只用于本次选择。分支同名不能证明交付，外部状态不会改写任务或验收文字。 */
export function TaskDevelopment({ task, project, value, change, focus }: {
  focus?: DevelopmentFocus
  task?: Task; project: string; value: string[]; change: (next: string[]) => void
}) {
  const panel = useRef<HTMLDetailsElement>(null)
  const anchor = useRef<HTMLDivElement>(null)
  const located = focus && task?.id === focus.task ? focusedDevelopment(focus, task.work, value) : ''

  const focusSequence = focus?.seq
  // 仅在新的显式定位请求到达时展开。用户随后手动修改、折叠或解除关联时不再滚动，也不触发候选读取。
  useEffect(() => {
    if (focusSequence === undefined || !panel.current) return
    panel.current.open = true
    const frame = requestAnimationFrame(() => {
      const row = anchor.current
      if (!row?.isConnected || !row.getClientRects().length) return
      row.focus({ preventScroll: true })
      row.scrollIntoView({ block: 'nearest' })
    })
    return () => cancelAnimationFrame(frame)
  }, [focusSequence])

  const [kind, setKind] = useState<DevelopmentKind>('branch')
  const [input, setInput] = useState('')
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [rows, setRows] = useState<Suggestion[]>()
  const current = useRef<AbortController | null>(null)
  useEffect(() => () => current.current?.abort(), [])

  /** 接收 next（目标类型），切换时撤销旧候选请求和待输入文本，无返回值或错误。已选内容跨环节保留。 */
  function select(next: DevelopmentKind) {
    current.current?.abort()
    setKind(next)
    setInput('')
    setLoading(false)
    setError('')
    setRows(undefined)
  }

  /** 接收 type（关联类别）、text（候选目标）及 identity（可选平台键），仅修改待保存选择，无返回值。重复操作不新增目标，校验错误留在面板内。 */
  function add(type: DevelopmentKind, text: string, identity?: string) {
    try {
      const next = selectDevelopment(value, developmentKey(type, text, identity))
      if (next !== value) change(next)
      setInput('')
      setError('')
    } catch (reason) { setError(reason instanceof Error ? reason.message : '请检查关联目标') }
  }

  /** 无参数，返回本次候选读取的完成通知。切换类别或关闭后忽略旧结果，错误不会清空任务已确认的引用。 */
  async function load() {
    current.current?.abort()
    const ctl = new AbortController()
    current.current = ctl
    setLoading(true)
    setError('')
    setRows(undefined)
    try {
      const list = await candidates(project, kind, ctl.signal)
      if (!ctl.signal.aborted) setRows(list)
    } catch (reason) {
      if (!ctl.signal.aborted) setError(reason instanceof Error ? reason.message : '暂时无法读取候选，请手动填写')
    } finally {
      if (!ctl.signal.aborted) setLoading(false)
    }
  }

  // 按完整提交优先、相同分支其次排序。仅为相关性提示，同名的远端分支不能触发自动绑定。
  const options = (rows ?? []).map(row => ({
    ...row, match: row.head && value.includes('commit:' + row.head) ? 2 : row.branch && value.includes('branch:' + row.branch) ? 1 : 0,
  })).sort((a, b) => b.match - a.match)
  return <details ref={panel} className="min-w-0 rounded-md border border-hairline p-3 text-sm" onChange={event => event.stopPropagation()}>
    <summary className="cursor-pointer font-medium">研发关联 · {value.length} 项{task && <span className="ml-2 font-mono text-xs text-muted">task:{task.number}</span>}</summary>
    <div className="mt-3 space-y-3">
      <p className="text-xs text-muted">关联随任务保存。平台状态仅供参考，验收结果请单独填写。</p>
      {!!task?.work?.previous_numbers?.length && <p className="text-xs text-muted">曾用编号 {task.work.previous_numbers.join('、')} · 历史提交请核对后手动关联。</p>}
      {Object.entries(task?.work?.deliveries ?? {}).map(([sha, item]) =>
        <p key={sha} className="break-all text-xs text-muted">{item.intent === 'closes' ? '已确认关闭' : '已提交验证'} · {item.branch} · {sha}</p>)}
      {value.some(key => /^commit:[0-9a-f]+$/.test(key)) && <p className="text-xs text-muted">保存后可在看板卡片上核实交付请求。</p>}
      {focus && !located && <div ref={anchor} tabIndex={-1} role="status" className="rounded-md bg-tone-warn-soft p-2 text-xs text-tone-warn">
        这条关联已变更、已解除或与当前草稿不一致，请核对任务。
      </div>}
      {value.map(key => {
        const target = developmentTarget(key)
        return <div key={key} ref={key === located ? anchor : undefined} tabIndex={key === located ? -1 : undefined}
          className={'flex items-center gap-2' + (key === located ? ' rounded-md bg-surface p-2 ring-1 ring-primary' : '')}>
          <span className="shrink-0 text-xs text-muted">{target.label}</span>
          <span className="min-w-0 flex-1 break-all text-xs">{target.href
            ? <a className="text-primary hover:underline" href={target.href} target="_blank" rel="noopener noreferrer">{target.value}</a>
            : <code>{target.value}</code>}</span>
          <button type="button" className="ui-btn ui-btn-sm" onClick={() => change(value.filter(item => item !== key))}>解除</button>
        </div>
      })}
      <div className="flex flex-wrap gap-1" role="group" aria-label="选择研发环节">
        {(Object.keys(developmentKinds) as DevelopmentKind[]).map(item =>
          <button type="button" key={item} aria-pressed={kind === item} className={'ui-btn ui-btn-sm' + (kind === item ? ' ui-btn-primary' : '')}
            onClick={() => select(item)}>{developmentKinds[item]}</button>)}
      </div>
      <div className="flex gap-2">
        <input className="ui-input min-w-0 flex-1" aria-label={'添加' + developmentKinds[kind]} value={input}
          placeholder={kind === 'branch' ? '分支名或 HTTPS 链接' : kind === 'commit' ? '完整提交标识或 HTTPS 链接' : '无参数的 HTTPS 页面链接'}
          onChange={event => setInput(event.target.value)}
          onKeyDown={event => {
            // 中文输入法确认候选时也会发出回车。只处理明确提交的文本，避免触发外层任务保存。
            if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
              event.preventDefault()
              if (input.trim()) add(kind, input)
            }
          }} />
        <button type="button" className="ui-btn shrink-0" disabled={!input.trim()} onClick={() => add(kind, input)}>添加</button>
      </div>
      {error && <p role="alert" className="text-xs text-tone-error">{error}</p>}
      {kind === 'branch' && task && <TaskWorkspacePanel task={task} selected={value} add={name => add('branch', name)} />}
      {kind === 'commit' && !!task?.commits?.length && <div className="space-y-1">
        <div className="text-xs text-muted">从本机扫描结果确认</div>
        {task.commits.map(row => <button type="button" key={row.sha} className="ui-btn ui-btn-sm w-full justify-start"
          disabled={value.includes('commit:' + row.sha)} onClick={() => add('commit', row.sha)}>
          <code>{row.sha.slice(0, 10)}</code><span className="truncate">{row.subject}</span></button>)}
      </div>}
      {kind !== 'branch' && <button type="button" className="ui-btn ui-btn-sm" disabled={loading} onClick={() => void load()}>
        {loading ? '读取中…' : kind === 'commit' ? '浏览最近 50 个提交' : '从平台读取' + developmentKinds[kind]}</button>}
      {rows && !rows.length && <p className="text-xs text-muted">没有候选，可直接填写目标。</p>}
      {!!options.length && <div className="max-h-56 space-y-1 overflow-y-auto">
        {options.map((row, i) => <button key={row.target + i} type="button"
          className="block w-full rounded border border-hairline p-2 text-left text-xs hover:bg-surface disabled:opacity-50"
          disabled={!row.target || value.includes([row.kind, row.identity, row.target].filter(Boolean).join(':'))}
          onClick={() => add(row.kind, row.target, row.identity)}>
          <span className="block break-words">{row.title}</span>
          <span className="block break-all text-muted">{row.match === 2 ? '同一提交 · ' : row.match === 1 ? '同名分支 · ' : ''}
            {row.kind !== 'commit' && !row.identity && '仅记录链接 · '}
            {row.identity && value.some(item => item.startsWith(row.kind + ':' + row.identity + ':') && !item.endsWith(':' + row.target)) && '更新原关联地址 · '}
            {row.branch} {row.head?.slice(0, 12)} {row.kind !== 'commit' && row.target}</span>
        </button>)}
      </div>}
    </div>
  </details>
}
