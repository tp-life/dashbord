/** 任务页的工作树选择器。所有目录、起点和编辑器候选只驻留在当前设备内存中。 */
import { useEffect, useRef, useState } from 'react'
import { openApi, type Opener, type Task } from './api'
import { developmentKey } from './taskDevelopmentRefs'
import { readWorkspace, runWorkspace, type TaskWorkspace, type WorkspaceAction } from './taskWorkspace'
import { useShell } from './runtime'

/** 输入 task（已有任务）、selected（当前关联）和 add（加入表单回调），返回按需加载的本机操作面板。
 * 无仓库或编辑器时保留手工输入。写入与表单保存分开，关闭面板不会撤销已执行的本机操作。 */
export function TaskWorkspacePanel({ task, selected, add }: { task: Task; selected: string[]; add: (branch: string) => void }) {
  const { notify } = useShell()
  const [ws, setWorkspace] = useState<TaskWorkspace>()
  const [editors, setEditors] = useState<Opener[]>([])
  const [editor, setEditor] = useState('')
  const [branch, setBranch] = useState('')
  const [name, setName] = useState('task/' + task.number)
  const [directory, setDirectory] = useState('task-' + task.number)
  const [tree, setTree] = useState(false)
  const [start, setStart] = useState('')
  const [preview, setPreview] = useState<WorkspaceAction>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const current = useRef<AbortController | null>(null)
  const writing = useRef(false)
  useEffect(() => () => current.current?.abort(), [])

  /** 无参数，返回读取完成通知。任务快照不匹配时拒绝执行，编辑器探测失败不阻止手工选择本机分支。 */
  async function load() {
    if (writing.current) return
    current.current?.abort()
    const ctl = new AbortController()
    current.current = ctl
    setBusy(true)
    setPreview(undefined)
    setWorkspace(undefined)
    setError('')
    setEditors([])
    setStart('')
    void openApi.openers().then(reply => {
      if (ctl.signal.aborted) return
      const list = reply.display ? reply.openers.filter(item => item.kind === 'editor') : []
      setEditors(list)
      setEditor(list[0]?.id ?? '')
    }, () => { /* 探测失败只影响本机打开，其他操作仍可继续。 */ })
    try {
      const next = await readWorkspace(task.project_id, task.id, ctl.signal)
      if (ctl.signal.aborted) return
      if (next.base.task_version !== task.updated_at) throw new Error('任务已更新，请重新打开任务')
      setWorkspace(next)
      setBranch(next.base.branch || Object.keys(next.branches)[0] || '')
    } catch (reason) {
      if (!ctl.signal.aborted) setError(reason instanceof Error ? reason.message : '无法读取本机仓库，可手工添加分支')
    } finally {
      if (!ctl.signal.aborted) setBusy(false)
    }
  }

  /** 无参数，仅准备操作快照，无返回值。使用完整本地提交作为起点，不将任意输入拼入执行命令。 */
  function prepare() {
    if (!ws) return
    setError('')
    try {
      const clean = name.trim()
      developmentKey('branch', clean)
      if (clean.includes(':') || Object.hasOwn(ws.branches, clean)) throw new Error('请填写尚不存在的本地分支名')
      if (tree && (!directory.trim() || /[\\/:]/.test(directory) || /^[.-]/.test(directory.trim()) || directory.includes('..'))) {
        throw new Error('请填写新的同级目录名称')
      }
      setPreview({ action: tree ? 'worktree' : 'branch', name: clean, start, start_head: start ? ws.branches[start] : ws.base.head, directory: tree ? directory.trim() : '' })
    } catch (reason) { setError(reason instanceof Error ? reason.message : '请核对分支与工作树名称') }
  }

  /** 无参数，返回实际执行完成通知。失败后废弃旧快照，禁止在结果不确定时直接重复创建。 */
  async function execute() {
    if (!ws || !preview || writing.current) return
    writing.current = true
    setBusy(true)
    setError('')
    try {
      await runWorkspace(task.project_id, task.id, ws, preview)
      if (preview.action === 'open') notify('已启动编辑器')
      else {
        // 任务表单可能在请求期间被切换，不直接写回旧选择；返回后用户显式选择新分支。
        notify('本机已创建 ' + preview.name + '，请在任务中确认关联')
        if (!current.current?.signal.aborted) {
          setBranch(preview.name)
          setWorkspace(undefined)
        }
      }
    } catch (reason) {
      const message = reason instanceof Error ? reason.message : '执行结果未知'
      if (current.current?.signal.aborted) notify(message, true)
      else { setError(message + '。请重新读取本机仓库核对。'); setWorkspace(undefined) }
    } finally {
      writing.current = false
      setPreview(undefined)
      setBusy(false)
    }
  }

  return <div className="space-y-2 text-xs">
    <button type="button" className="ui-btn ui-btn-sm" disabled={busy} onClick={() => void load()}>
      {busy ? '处理中…' : ws ? '刷新本机仓库' : '读取本机分支和工作树'}</button>
    {error && <p role="alert" className="break-words text-tone-error">{error}</p>}
    {!busy && !ws && !error && branch && !selected.includes('branch:' + branch) &&
      <button type="button" className="ui-btn ui-btn-sm" onClick={() => add(branch)}>关联新分支 {branch}</button>}
    {ws && <>
      <p className="break-all text-muted">{ws.base.root} · {ws.base.branch || '游离提交'} · {ws.base.head.slice(0, 12)}</p>
      {preview ? <div className="space-y-2 rounded border border-hairline p-2">
        {preview.action === 'open' ? <p className="break-all">使用 {editors.find(item => item.id === preview.editor)?.name} 打开 {preview.tree.path} · {preview.tree.branch || preview.tree.head}</p> :
          <>
            <p className="break-all">从 {preview.start || '当前 HEAD'}（{preview.start_head}）创建分支 {preview.name}。</p>
            {preview.action === 'worktree' && <p className="break-all">在仓库同级新建目录 {preview.directory}，在新工作树检出该分支。</p>}
            <p>当前工作树保持不变。操作立即生效，取消任务编辑不会删除新分支或目录。</p>
          </>}
        <div className="flex gap-2">
          <button type="button" disabled={busy} className="ui-btn ui-btn-sm" onClick={() => setPreview(undefined)}>返回</button>
          <button type="button" disabled={busy} className="ui-btn ui-btn-sm ui-btn-primary" onClick={() => void execute()}>
            {preview.action === 'open' ? '确认打开' : '确认创建'}</button>
        </div>
      </div> : <>
        <div className="flex gap-2">
          <select className="ui-select min-w-0 flex-1" aria-label="已有分支" value={branch} onChange={event => setBranch(event.target.value)}>
            {Object.keys(ws.branches).sort().map(item => <option key={item} value={item}>{item} · {ws.branches[item].slice(0, 10)}</option>)}
          </select>
          <button type="button" className="ui-btn ui-btn-sm" disabled={!branch || selected.includes('branch:' + branch)} onClick={() => add(branch)}>关联分支</button>
        </div>
        <details className="space-y-2">
          <summary className="cursor-pointer text-primary">创建分支或工作树</summary>
          <label className="block">起点<select className="ui-select" value={start} onChange={event => setStart(event.target.value)}>
            <option value="">当前 HEAD</option>
            {Object.keys(ws.branches).sort().map(item => <option key={item} value={item}>{item}</option>)}
          </select></label>
          <label className="block">新分支<input className="ui-input" value={name} onChange={event => setName(event.target.value)} /></label>
          <label className="flex items-center gap-1"><input type="checkbox" checked={tree} onChange={event => setTree(event.target.checked)} />同时创建独立工作树</label>
          {tree && <label className="block">同级目录名<input className="ui-input" value={directory} onChange={event => setDirectory(event.target.value)} /></label>}
          <button type="button" className="ui-btn ui-btn-sm" onClick={prepare}>预览创建</button>
        </details>
        {editors.length > 0 ? <label className="block">本机编辑器<select className="ui-select" value={editor} onChange={event => setEditor(event.target.value)}>
          {editors.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
        </select></label> : <p className="text-muted">暂无可用的图形编辑器，可手动打开以下目录。</p>}
        {ws.trees.map(item => <div key={item.path} className="flex flex-wrap items-center gap-2">
          <span className="min-w-0 flex-1 break-all">{item.branch || '游离提交'} · {item.head.slice(0, 10)}<br />{item.path}</span>
          {item.branch && <button type="button" className="ui-btn ui-btn-sm" disabled={selected.includes('branch:' + item.branch)} onClick={() => add(item.branch)}>关联</button>}
          {!!editors.length && <button type="button" className="ui-btn ui-btn-sm" onClick={() => setPreview({ action: 'open', tree: item, editor })}>打开</button>}
        </div>)}
      </>}
    </>}
  </div>
}
