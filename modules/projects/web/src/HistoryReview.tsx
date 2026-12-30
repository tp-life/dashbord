/** 历史预览、批准和本机恢复引用只在当前弹窗存活。重新打开必须向仓库查询，禁止从草稿重放命令。 */
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice } from './runtime'
import { LocalCICheck, type CheckResume } from './LocalCICheck'
import { useGitWriteAccess } from './useGitWriteAccess'
import { useResourceSuspension } from './useResourceVisibility'
import type { GitStatus, HubProject } from './api'

const actions = {
  commit: '提交暂存内容',
  amend: '替换上次提交',
  recover: '新建恢复分支',
  soft: 'Soft · 只移动分支',
  mixed: 'Mixed · 一并重置暂存区',
  hard: 'Hard · 同步干净工作区',
}
const sources = { saved: '恢复点', commit: '当前历史', reflog: 'HEAD 操作日志' }
type Action = keyof typeof actions
type Source = keyof typeof sources
type Intent = { action: Action; message?: string; target?: string; branch?: string }
type Row = { source: Source; oid: string; at: string; ref: string; subject: string }
type History = { rows: Row[]; warnings: string[]; head: string; branch: string }
type Preview = {
  token: string; branch: string; head: string; current: string; target: string
  staged: string; changes: string; whitespace: boolean; untracked: number; unstaged: number
  description: string; save_head: boolean; save_index: boolean; removed: number; published: number; remote_count: number
}
type Receipt = { applied: boolean; recovery: string[]; status?: GitStatus | null; project: HubProject }
type Props = {
  project: HubProject
  initial?: { message: string; amend: boolean }
  close: () => void
  changed: (reply?: Receipt) => void
}

/** 接收项目、可选的提交草稿、关闭与仓库刷新回调，返回操作选择和批准对话框。
 * 读取历史失败可输入完整提交号。确认失败后废弃凭据，保留输入并要求用户核对仓库现状。
 */
export function HistoryReview({ project, initial, close, changed }: Props) {
  const url = '/api/projects-hub/' + encodeURIComponent(project.id) + '/git/history'
  const [action, setAction] = useState<Action>(initial ? initial.amend ? 'amend' : 'commit' : 'recover')
  const [source, setSource] = useState<Source>('saved')
  const [branch, setBranch] = useState('')
  const [message, setMessage] = useState(initial?.message || '')
  const [target, setTarget] = useState('')
  const [history, setHistory] = useState<History>()
  const [reload, setReload] = useState(0)
  const [approval, setApproval] = useState<{ intent: Intent; view: Preview }>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [check, setCheck] = useState<string>()
  const [resume, setResume] = useState<CheckResume>()
  const [understood, setUnderstood] = useState(false)
  const sending = useRef(false)
  const access = useGitWriteAccess(project)
  // 保留输入的提交说明和起点。无论是否已经收到预览，切回页面后都要重新核对影响及本机检查。
  useResourceSuspension(() => {
    setApproval(undefined)
    setUnderstood(false)
    // 用户已选择检查时保留阻断。重新预览命中相同历史摘要后才能读取原运行，不能静默降级为普通提交。
    setCheck(old => old === undefined ? undefined : '')
    if (sending.current || approval) setError('页面已离开，请先核对仓库状态和恢复点，再重新预览')
  })
  const view = approval?.view
  const composing = action === 'amend' || action === 'commit'
  const waiting = !!view && composing && check === ''
  const rows = history?.rows.filter(row => row.source === source) || []
  const canPreview = composing ? !!message.trim()
    : /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(target.trim()) && (action !== 'recover' || !!branch.trim())

  useEffect(() => {
    if (composing || approval) return
    const ctl = new AbortController()
    setHistory(undefined)
    /** 无参数，返回本次加载的异步结果。旧请求不能覆盖切换项目或刷新后看到的记录。 */
    async function read() {
      try {
        const data = await api<History>(url, { signal: ctl.signal, cache: 'no-store' })
        if (ctl.signal.aborted) return
        setHistory(data)
        if (!data.rows.some(row => row.source === 'saved')) setSource('commit')
      } catch (reason) {
        if (!ctl.signal.aborted) setError(reason instanceof Error ? reason.message : '无法读取历史')
      }
    }
    void read()
    return () => ctl.abort()
  }, [url, composing, reload, approval])

  /** 无参数，返回预览或确认的异步结果。批准提交的参数来自刚展示的不可变快照，任何失败都不自动重试。 */
  async function proceed() {
    if (!access.isCurrent() || sending.current || waiting || !canPreview || (view?.save_head && !understood)) return
    sending.current = true
    setBusy(true)
    setError('')
    try {
      if (!approval) {
        const intent: Intent = composing ? { action, message: message.trim() } :
          { action, target: target.trim(), branch: action === 'recover' ? branch.trim() : undefined }
        const data = await api<Preview>(url + '/preview', { method: 'POST', body: JSON.stringify(intent), timeoutMs: 25000 })
        if (!access.isCurrent()) return
        setCheck(old => old === undefined ? undefined : '')
        setUnderstood(false)
        setApproval({ intent, view: data })
        return
      }
      // 一旦尝试写入，回执可能已经消耗。即使网络中断也不能在下次预览恢复旧运行。
      setResume(undefined)
      const reply = await api<Receipt>(url, {
        method: 'POST', body: JSON.stringify({ ...approval.intent, token: approval.view.token, local_ci: composing ? check : undefined }), timeoutMs: 25000,
      })
      if (!access.isCurrent()) return
      if (reply?.applied !== true || reply.project?.id !== project.id) throw new Error('未收到匹配的操作回执')
      changed(reply)
    } catch (reason) {
      if (!access.isCurrent()) return
      if (approval) {
        changed()
        setApproval(undefined)
      }
      setError((reason instanceof Error ? reason.message : '操作未确认') + (approval ? '。请先核对实际状态和恢复点。' : ''))
    } finally {
      sending.current = false
      setBusy(false)
    }
  }

  return <Dialog title={initial ? actions[action] : '历史与恢复'} description={project.name}
    onClose={() => { if (!sending.current) close() }}
    footer={<>
      <button type="button" className="ui-btn" disabled={busy} onClick={close}>取消</button>
      {view && <button type="button" className="ui-btn" disabled={busy} onClick={() => setApproval(undefined)}>返回修改</button>}
      <button type="button" className="ui-btn ui-btn-primary" disabled={busy || waiting || !canPreview || (view?.save_head && !understood)}
        onClick={() => void proceed()}>{busy ? '处理中…' : view ? '确认执行' : '预览影响'}</button>
    </>}>
    <div className="space-y-3 break-words text-sm">
      {error && <Notice tone="error">{error}</Notice>}
      {!approval ? <fieldset disabled={busy} className="min-w-0 space-y-3">
        {!initial && <label className="block">操作
          <select className="ui-input mt-1 w-full" value={action}
            onChange={e => { setAction(e.target.value as Action); setError('') }}>
            {(['recover', 'soft', 'mixed', 'hard', 'amend'] as const).map(key =>
              <option key={key} value={key}>{actions[key]}</option>)}
          </select>
        </label>}
        {composing ? <label className="block">提交说明
          <textarea rows={5} className="ui-input mt-1 h-auto w-full" value={message} onChange={e => setMessage(e.target.value)} />
        </label> : <>
          <div className="flex flex-wrap gap-1">
            {(Object.keys(sources) as Source[]).map(key => <button type="button" key={key}
              className={'ui-btn text-xs ' + (source === key ? 'ui-btn-primary' : 'ui-btn-ghost')}
              aria-pressed={source === key} onClick={() => { setSource(key); setTarget('') }}>{sources[key]}</button>)}
            <button type="button" className="ui-btn ml-auto text-xs" onClick={() => { setTarget(''); setError(''); setReload(n => n + 1) }}>刷新</button>
          </div>
          {history && <p className="text-xs text-muted">当前 · {history.branch || '游离 HEAD'} · {history.head.slice(0, 12) || '无提交'}</p>}
          {history?.warnings.map(warning => <p className="text-tone-warn" key={warning}>{warning}</p>)}
          <div className="max-h-56 overflow-auto rounded border border-hairline">
            {!history && !error && <p className="p-3">正在读取本机记录…</p>}
            {history && !rows.length && <p className="p-3 text-muted">没有可用记录</p>}
            {rows.map((row, i) => <button type="button" key={i} onClick={() => setTarget(row.oid)}
              className={'block w-full border-b border-hairline p-2 text-left text-xs last:border-0 ' +
                (target === row.oid ? 'bg-tone-info-soft' : 'hover:bg-surface-sunken')}>
              <span className="text-muted">{new Date(row.at).toLocaleString()} · {row.oid.slice(0, 12)}</span>
              {row.ref && <span className="block break-all font-mono">{row.ref}</span>}
              <span className="block break-all">{row.source === 'saved' && (row.ref.endsWith('-index') ? '原暂存区 · ' : '原提交 · ')}{row.subject}</span>
            </button>)}
          </div>
          <p className="text-xs text-muted">历史和 Reflog 各显示最近 100 条。日志可能过期，也无法找回从未保存的改动。</p>
          <label className="block">目标提交号
            <input className="ui-input mt-1 w-full font-mono text-xs" placeholder="选择上方记录或粘贴完整提交号"
              value={target} onChange={e => setTarget(e.target.value)} />
          </label>
          {action === 'recover' && <label className="block">新分支名称
            <input className="ui-input mt-1 w-full" value={branch} onChange={e => setBranch(e.target.value)} />
          </label>}
        </>}
      </fieldset> : view && <>
        <strong>{actions[action]}</strong>
        <p>{view.description}</p>
        <div className="space-y-1 break-all rounded bg-surface-sunken p-3 text-xs">
          <p>工作树 · {project.local_dir}</p>
          <p>当前 · {view.branch || '游离 HEAD'} · {view.current}</p>
          <code className="select-all">{view.head || '首次提交'}</code>
          {approval.intent.target && <>
            <p>目标 · {approval.intent.branch || view.branch} · {view.target}</p>
            <code className="select-all">{approval.intent.target}</code>
          </>}
        </div>
        {approval.intent.message && <p className="whitespace-pre-wrap break-all">{approval.intent.message}</p>}
        {view.save_head && <>
          <p className="text-tone-warn">离开当前分支的提交共 {view.removed} 个，其中 {view.published} 个可从本机远端跟踪引用到达。</p>
          <p className="text-xs text-muted">依据本机 {view.remote_count} 条远端跟踪引用估算，未联网确认。即使为零也可能已发布。改写共享历史后，普通推送可能被拒绝。</p>
        </>}
        {action !== 'recover' && <>
          <p>未暂存 {view.unstaged} 项 · 未跟踪 {view.untracked} 项</p>
          <p className="text-xs">暂存区 · {view.staged ? view.whitespace ? '检测到空白或冲突标记问题，请核对' : 'Git 差异检查通过' : '无暂存改动'}</p>
          {view.staged && <pre className="max-h-40 overflow-auto rounded bg-surface-sunken p-2 text-xs">{view.staged}</pre>}
        </>}
        {composing && <LocalCICheck project={project} purpose={action === 'amend' ? 'amend' : 'commit'}
          history={view.token} resume={resume} remember={setResume} value={check} change={setCheck} busy={busy} />}
        {view.changes && <>
          <p>{action === 'recover' ? '所选提交的改动' : '当前提交与目标的差异'}</p>
          <pre className="max-h-40 overflow-auto rounded bg-surface-sunken p-2 text-xs">{view.changes}</pre>
        </>}
        {view.save_head && <label className="flex items-start gap-2">
          <input type="checkbox" className="mt-1" checked={understood} disabled={busy} onChange={e => setUnderstood(e.target.checked)} />
          已核对重写影响。执行前将在本机保存原提交{view.save_index && '和原暂存内容'}，可从恢复点新建分支。
        </label>}
      </>}
    </div>
  </Dialog>
}
