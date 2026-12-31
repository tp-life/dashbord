/** 分支页的本机工作树管理。展开时才扫描设备，预览期间锁定原选择，执行失败保留现场并提示核对。 */
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { openApi, scriptsApi, type Opener, type ScriptRun } from './api'
import { Notice, useLiveEvent, useShell } from './runtime'
import { useGitReceipts, type GitInterruption } from './useGitReceipts'
import { useResourceWindow } from './useResourceVisibility'
import { applyTree, listTrees, previewTree, type TreeCatalog, type TreeChoice, type TreePreview, type TreeRow } from './worktrees'

const labels = { checkout: '检出已有分支', worktree: '创建分支和工作树', remove: '移除工作树', port: '更新端口', open: '打开编辑器', run: '运行命令' }
type Props = {
  writable: boolean; id: string; seq: number
  isCurrent: () => boolean; onInterrupted: GitInterruption
  onRun: (id: string) => void; onBumped: () => void
}
type Choose = (choice: TreeChoice) => void

/** 接收 Props（项目、写权限、刷新序号与更新回调），返回折叠入口。关闭时销毁目录和授权草稿，无外部写入或异常。 */
export function WorktreesPanel(props: Props) {
  const [expanded, setExpanded] = useState(false)
  const { visibility } = useResourceWindow()
  return <section className="ui-card min-w-0 space-y-3 p-3 text-[13px]">
    <button type="button" className="flex w-full items-center justify-between gap-3 text-left" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      <strong>本机工作树</strong><span className="text-xs text-muted">{expanded ? '收起' : '查看目录、端口与运行状态'}</span>
    </button>
    {/* 权限变化时仅重建清单，保留面板的展开状态，清除旧操作预览和端口输入。 */}
    {expanded && visibility > 0 && <TreeManager key={visibility + (props.writable ? 'write' : 'read')} {...props} />}
  </section>
}

/** 接收 Props（项目、写权限、仓库更新序号、运行和刷新回调），返回清单与二次确认。
 * 只读时保留路径和运行状态，不探测编辑器。读取可取消，执行结果未知时禁止重试旧预览。
 */
function TreeManager({ writable, id, seq, isCurrent, onInterrupted, onRun, onBumped }: Props) {
  // 清单随折叠和授权变化销毁。已发出的请求可能在后台完成，恢复提示交给外层项目详情保留。
  const begin = useGitReceipts(id, writable, onInterrupted)
  const { notify, confirm } = useShell()
  const [catalog, setCatalog] = useState<TreeCatalog>()
  const [preview, setPreview] = useState<TreePreview>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [editors, setEditors] = useState<Opener[]>([])
  const [editor, setEditor] = useState('')
  const request = useRef<AbortController | null>(null)
  const writing = useRef(false)

  /** 无入参，返回最新一次读取的完成通知。切换项目、关闭或重读时忽略旧响应，无法探测编辑器不影响其余操作。 */
  const load = useCallback(async () => {
    if (writing.current) return
    request.current?.abort()
    const ctl = new AbortController()
    request.current = ctl
    setBusy(true)
    setPreview(undefined)
    setError('')
    if (writable) void openApi.openers().then(reply => {
      if (ctl.signal.aborted) return
      const options = reply.display ? reply.openers.filter(app => app.kind === 'editor') : []
      setEditors(options)
      setEditor(old => options.some(app => app.id === old) ? old : options[0]?.id ?? '')
    }, () => { if (!ctl.signal.aborted) { setEditors([]); setEditor('') } })
    try {
      const next = await listTrees(id, ctl.signal)
      if (!ctl.signal.aborted) setCatalog(next)
    } catch (reason) {
      if (!ctl.signal.aborted) { setCatalog(undefined); setError(reason instanceof Error ? reason.message : '清单不可用') }
    } finally {
      if (!ctl.signal.aborted) setBusy(false)
    }
  }, [id, writable])

  // 刷新序号可能在写回期间更新，只在面板销毁时取消当前读取，避免写入结束后停在忙碌状态。
  useLayoutEffect(() => () => request.current?.abort(), [])
  // 同一轮挂载中被撤销的面板无需启动设备扫描。等待本轮提交完成，避免先后两次扫描同时探测相同端口。
  useEffect(() => {
    let active = true
    queueMicrotask(() => { if (active) void load() })
    return () => { active = false }
  }, [load, seq])
  useLiveEvent(event => {
    if (event.type === 'projects.changed' || event.type === 'reset' || (event.task?.module === 'projects' && event.task.kind === 'script')) void load()
  })

  /** 以 choice（用户选择）取得只读预览，返回完成通知。后台更新使原请求失效，阻断原因在面板内展示。 */
  async function choose(choice: TreeChoice) {
    if (!writable || !isCurrent() || !catalog || busy || writing.current) return
    request.current?.abort()
    const ctl = new AbortController()
    request.current = ctl
    setBusy(true)
    setError('')
    try {
      const result = await previewTree(id, catalog, choice, ctl.signal)
      if (!ctl.signal.aborted && isCurrent()) setPreview(result)
    } catch (reason) {
      if (!ctl.signal.aborted) setError(reason instanceof Error ? reason.message : '无法预览')
    } finally {
      if (!ctl.signal.aborted) setBusy(false)
    }
  }

  /** 接收可选 run（已登记的命令），返回一次确认的完成通知。停止核对当前项目和运行标识，禁止把进程号作为授权。 */
  async function execute(run?: ScriptRun) {
    const ctl = request.current
    if (!writable || !isCurrent() || writing.current || (!run && !preview) || !ctl || ctl.signal.aborted) return
    const finish = begin('tree')
    let verified = false
    writing.current = true
    setBusy(true)
    setPreview(undefined)
    try {
      if (run) {
        const result = await scriptsApi.stop(id, run.id)
        if (result?.ok !== true) throw new Error('停止请求缺少确认回执')
      } else if (preview) {
        // 显式启动成功后仅定位新任务，切换页签不改变服务端进程生命周期。
        const started = await applyTree(id, preview)
        if (ctl.signal.aborted || !isCurrent()) return
        if (started && preview.request.action === 'run') onRun(started)
      }
      if (ctl.signal.aborted || !isCurrent()) return
      verified = true
      notify(run ? '已请求停止命令' : preview?.request.action === 'run' ? '命令已启动，可在底部控制台查看输出' : '本机操作已完成')
    } catch (reason) {
      if (!ctl.signal.aborted && isCurrent()) notify((reason instanceof Error ? reason.message : '未收到执行结果') + '。请核对当前目录和运行记录。', true)
    } finally {
      finish(verified)
      writing.current = false
      if (!ctl.signal.aborted && isCurrent()) {
        if (preview?.request.action === 'checkout' || preview?.request.action === 'worktree') onBumped()
        void load()
      }
    }
  }

  /** 接收 row（工作树清单行）和 run（运行快照），打开停止确认，无返回值。
   * 同一项目可在多个目录运行同名命令。通用命令没有工作树字段，仅能出现在当前绑定行，绝不按名称或端口推断运行标识。 */
  function stop(row: TreeRow, run: ScriptRun) {
    const ctl = request.current
    if (!writable || !isCurrent() || busy || writing.current || !ctl || ctl.signal.aborted) return
    if (!run.id || run.project_id !== id || run.status !== 'running' ||
      (run.worktree ? run.worktree !== row.path : !row.current)) {
      notify('运行记录与工作树不符，请刷新后核对', true)
      return
    }
    // 宿主确认可以活得比当前清单更久。必须使用打开时的读取凭据，刷新后不能将旧停止意图带到新运行。
    confirm({ title: '停止 ' + run.name + '？', description: row.path + (run.port ? ' · PORT=' + run.port : ''), confirmLabel: '停止命令',
      onConfirm: async () => { if (!ctl.signal.aborted && isCurrent()) await execute(run) } })
  }

  return <>
    <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
      <button type="button" className="ui-btn ui-btn-ghost" disabled={busy} onClick={() => void load()}>{busy ? '处理中…' : '刷新'}</button>
      {catalog && <span>{catalog.rows.length} 个目录 · 合入目标 {catalog.target || '未设置'}</span>}
      {!!editors.length && <select aria-label="工作树编辑器" className="ui-input ml-auto max-w-full" value={editor} disabled={busy || !!preview} onChange={e => setEditor(e.target.value)}>
        {editors.map(app => <option key={app.id} value={app.id}>{app.name}</option>)}
      </select>}
    </div>
    {error && <Notice tone="error">{error}</Notice>}
    {writable && preview && <div role="region" aria-label="工作树操作预览" className="space-y-2 rounded-md border border-hairline p-3">
      <strong>{labels[preview.request.action]} · {preview.plan.tree.branch || '游离提交'}</strong>
      <p className="select-text break-all font-mono text-xs">{preview.plan.tree.path}<br />{preview.plan.tree.head}</p>
      <p>{preview.plan.port ? 'PORT=' + preview.plan.port : '不覆盖 PORT'}</p>
      {preview.request.action === 'open' && <p>编辑器 · {editors.find(app => app.id === editor)?.name}</p>}
      {preview.request.action === 'port' && <p>仅修改此目录的本机设置。启动时从工作树面板选择命令才会应用。</p>}
      {preview.request.action === 'remove' && <p>已核对合入 {preview.plan.target}。将删除该工作目录及其本机端口设置，保留分支。请确认没有其他程序正在使用。</p>}
      {preview.plan.command && <p className="break-all">将执行 <code>{preview.plan.command}</code>。项目脚本可能执行任意代码，请先确认此工作树及依赖可信。</p>}
      <div className="flex flex-wrap gap-2">
        <button type="button" className="ui-btn ui-btn-primary" disabled={busy} onClick={() => void execute()}>确认{labels[preview.request.action]}</button>
        <button type="button" className="ui-btn ui-btn-ghost" onClick={() => setPreview(undefined)}>取消</button>
      </div>
    </div>}
    {catalog && <fieldset className="min-w-0 space-y-3 disabled:opacity-60" disabled={busy || !!preview} hidden={!!preview}>
      {!catalog.processes_known && <p>无法完整读取本用户的进程目录，移除已停用。</p>}
      {catalog.rows.map(row => <TreeItem key={row.path + ':' + row.port} row={row} editor={editor} writable={writable} choose={choose} stop={stop} />)}
      {writable && <TreeCreation catalog={catalog} choose={choose} />}
    </fieldset>}
  </>
}

/** 输入 row（单树状态）、editor（编辑器）、writable（布尔写权限）及 choose、stop 回调，返回操作行。异常目录只展示原因，禁用写入口。 */
function TreeItem({ row, editor, writable, choose, stop }: { row: TreeRow; editor: string; writable: boolean; choose: Choose; stop: (row: TreeRow, run: ScriptRun) => void }) {
  const [port, setPort] = useState(row.port ? String(row.port) : '')
  const [script, setScript] = useState('')
  const tree = { path: row.path, branch: row.branch, head: row.head }
  const selected = row.scripts?.some(item => item.id === script) ? script : ''
  return <article className="min-w-0 space-y-2 border-t border-hairline pt-3">
    <div className="flex flex-wrap items-center gap-2">
      <strong className="break-all">{row.branch || '游离提交'}</strong>
      <code className="text-xs text-muted">{row.head.slice(0, 10)}</code>
      {row.main && <span>主工作树</span>}{row.current && <span>当前绑定</span>}{row.locked && <span>已锁定</span>}
    </div>
    <p className="select-text break-all font-mono text-xs text-muted">{row.path}</p>
    {row.tasks?.map(task => <p key={task} className="break-all">关联任务 · {task}</p>)}
    {row.problem ? <Notice tone="error">{row.problem}</Notice> : <>
      <p className="break-all text-xs text-muted">
        {row.changes - row.untracked} 项修改 · {row.untracked} 项未跟踪 · {row.ignored} 项忽略
        {row.port ? ' · PORT=' + row.port + (row.occupied ? ' 已占用或不可用' : ' 可用') : ' · 未指定端口'}
        {!!row.pids?.length && ' · 进程 PID ' + row.pids.join('、')}
      </p>
      {writable && row.runs?.map(run => <button key={run.id} type="button" className="ui-btn ui-btn-ghost" onClick={() => stop(row, run)}>停止 {run.name}{run.port ? ' · ' + run.port : ''}</button>)}
      {writable && <div className="flex flex-wrap items-center gap-2">
        {editor && <button type="button" className="ui-btn ui-btn-ghost" onClick={() => choose({ action: 'open', tree, editor })}>打开</button>}
        <input aria-label="工作树端口" className="ui-input w-28" type="number" min={1024} max={65535} placeholder="端口" value={port} onChange={e => setPort(e.target.value)} />
        <button type="button" className="ui-btn ui-btn-ghost" disabled={Number(port) === row.port} onClick={() => choose({ action: 'port', tree, port: Number(port) })}>{port ? '设置端口' : '清除端口'}</button>
        {!!row.scripts?.length && <>
          <select aria-label="根目录命令" className="ui-input max-w-full" value={selected} onChange={e => setScript(e.target.value)}>
            <option value="">选择根目录命令</option>
            {row.scripts.map(sc => <option key={sc.id} value={sc.id}>{sc.command}</option>)}
          </select>
          <button type="button" className="ui-btn ui-btn-ghost" disabled={!selected || row.occupied || Number(port) !== row.port} onClick={() => choose({ action: 'run', tree, script_id: selected })}>预览运行</button>
        </>}
        {!row.main && !row.current && <button type="button" className="ui-btn ui-btn-ghost ml-auto" disabled={!!row.blockers.length} onClick={() => choose({ action: 'remove', tree })}>预览移除</button>}
      </div>}
      {!row.main && !row.current && !!row.blockers.length && <p className="text-xs text-muted">暂不可移除 · {row.blockers.join('。')}</p>}
    </>}
  </article>
}

/** 以 catalog（当前快照）和 choose（预览回调）生成创建表单。已有分支固定到自身提交，过期输入交由服务端拒绝。 */
function TreeCreation({ catalog, choose }: { catalog: TreeCatalog; choose: Choose }) {
  const [existing, setExisting] = useState(false)
  const [name, setName] = useState('')
  const [start, setStart] = useState('')
  const [directory, setDirectory] = useState('')
  const [port, setPort] = useState('')
  const branches = Object.keys(catalog.branches).sort()
  const available = branches.filter(branch => !catalog.rows.some(row => row.branch === branch))
  const source = existing ? name : start
  const head = source ? catalog.branches[source] : catalog.base.head
  return <details className="border-t border-hairline pt-3">
    <summary className="cursor-pointer font-medium">新建工作树</summary>
    <div className="mt-3 flex flex-wrap items-center gap-2">
      <select className="ui-input max-w-full" aria-label="分支方式" value={existing ? 'existing' : 'new'} onChange={e => { setExisting(e.target.value === 'existing'); setName('') }}>
        <option value="new">新建分支</option><option value="existing">已有分支</option>
      </select>
      {existing ? <select className="ui-input max-w-full" aria-label="未占用的分支" value={name} onChange={e => setName(e.target.value)}>
        <option value="">选择未占用的分支</option>
        {available.map(branch => <option key={branch}>{branch}</option>)}
      </select> : <>
        <input className="ui-input max-w-full" aria-label="新分支" placeholder="新分支名称" value={name} onChange={e => setName(e.target.value)} />
        <select className="ui-input max-w-full" aria-label="起点" value={start} onChange={e => setStart(e.target.value)}>
          <option value="">从当前提交创建</option>
          {branches.map(branch => <option key={branch} value={branch}>从 {branch} 创建</option>)}
        </select>
      </>}
      <input className="ui-input max-w-full" aria-label="新同级目录" placeholder="新同级目录名" value={directory} onChange={e => setDirectory(e.target.value)} />
      <input className="ui-input w-32" aria-label="可选端口" type="number" min={1024} max={65535} placeholder="端口（可选）" value={port} onChange={e => setPort(e.target.value)} />
      <button type="button" className="ui-btn ui-btn-primary" disabled={!head || !name.trim() || !directory.trim() || (existing && !available.includes(name))} onClick={() => choose({
        action: existing ? 'checkout' : 'worktree', name: name.trim(), start: source, start_head: head, directory: directory.trim(), port: Number(port),
      })}>预览创建</button>
    </div>
    <p className="mt-2 text-xs text-muted">仅从此面板启动的命令使用本机 PORT 覆盖。命令需要支持该变量，端口不会被预留。</p>
  </details>
}
