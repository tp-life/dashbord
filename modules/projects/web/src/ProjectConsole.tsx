/** 项目级底部控制台。页面只持有浏览状态和当前读取请求，运行、取消和回收均由原项目执行器负责。 */
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { ChevronDown, ChevronUp, Copy, Download, Pause, Play, RefreshCw, RotateCcw, Square, Terminal, X } from 'lucide-react'
import { CAP, COPY_FAILED, Notice, copyText, useCapability, useLiveEvent, useShell } from './runtime'
import { openApi, scriptsApi, fmtDuration, relTime, type Opener, type ScriptRun, type HubProject } from './api'
import { AIDiagnosePanel, AIDiagnoseTrigger, useAIDiagnose } from './AIDiagnoseBox'
import { ConsoleReplay } from './ConsoleReplay'
import { useExecutionScope } from './useExecutionScope'
import { useResourceSuspension, useResourceWindow } from './useResourceVisibility'
import { appendLog, consoleLines, consolePages, emptyLog, inConsolePage, type ConsoleLog, type ConsolePage } from './consoleModel'

/** focus 表示一次显式定位，重复点击同一运行也可再次展开。普通后台状态更新不抢占当前任务。 */
interface Props { project: HubProject; focus?: { id: string; project: string }; docked?: boolean }
const statuses = { running: '运行中', error: '失败', success: '成功', cancelled: '已停止' }

/** 接收 project（项目与本机绑定）和 focus（外部定位），返回能力范围内的控制台。权限撤销时立即销毁内存视图，无异常。 */
export function ProjectConsole(props: Props) {
  const capability = useCapability(CAP.projectScripts)
  if (!capability.available) return null
  return <ConsoleBody key={JSON.stringify([props.project.id, props.project.local_dir])} {...props} />
}

/** 接收项目及可选定位请求，返回项目内共用的任务列表和单一活动日志。网络失败保留上次结果供核对，不自动重发写操作。 */
function ConsoleBody({ project, focus, docked }: Props) {
  const { notify, confirm } = useShell()
  const [mode, setMode] = useState<'open' | 'folded' | 'closed'>('folded')
  const [page, setPage] = useState<ConsolePage>('运行')
  const [runs, setRuns] = useState<ScriptRun[]>([])
  const [selected, setSelected] = useState('')
  const [readError, setReadError] = useState('')
  const [replay, setReplay] = useState<ScriptRun>()
  const [stopping, setStopping] = useState('')
  const [refresh, setRefresh] = useState(0)
  const windowScope = useResourceWindow()
  const { visibility } = windowScope
  const logs = useMemo(() => new Map<string, ConsoleLog>(), [visibility])
  const request = useRef<AbortController | null>(null)
  const live = useRef(0)
  const consumed = useRef<Props['focus']>(undefined)
  const id = project.id
  const open = mode === 'open'
  const running = runs.filter((run) => run.status === 'running').length

  /** 无参读取本项目的任务索引，返回完成信号。新请求取消旧读取，淘汰时一并删除日志。失败不改变已启动的任务。 */
  const load = useCallback(async () => {
    if (!visibility || visibility !== live.current || document.hidden) return
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    try {
      const result = await scriptsApi.runs(id, controller.signal)
      if (controller.signal.aborted) return
      const current = result.runs
      if (current.some(item => !item.id || item.project_id !== id)) throw new Error('运行记录归属变化')
      setRuns(current)
      setReadError('')
      for (const key of logs.keys()) if (!current.some((item) => item.id === key)) logs.delete(key)
    } catch (cause) {
      if (!controller.signal.aborted) setReadError(cause instanceof Error ? cause.message : '运行记录不可用')
    } finally {
      if (request.current === controller) request.current = null
    }
  }, [id, visibility, logs])

  /** 接收 run（本机运行标识），展开对应任务的日志，无返回值。只刷新索引，禁止在定位时启动脚本。 */
  const show = useCallback((run: string) => {
    setSelected(run)
    setMode('open')
    setPage('日志')
    void load()
  }, [load])

  // 恢复后只重新读取索引和当前任务，切网或隐藏时销毁旧日志、定位和待确认操作，不触发进程停止。
  useLayoutEffect(() => {
    live.current = visibility
    setRuns([])
    setReplay(undefined)
    setReadError('')
    void load()
    return () => { live.current = 0; request.current?.abort() }
  }, [visibility, load])
  useEffect(() => {
    if (!visibility || focus?.project !== id || !focus.id || consumed.current === focus) return
    consumed.current = focus
    show(focus.id)
  }, [focus, id, show, visibility])
  useLiveEvent((event) => {
    if (event.type === 'reset' || (event.task?.module === 'projects' && event.task.kind === 'script')) void load()
  })
  // 断线期间只有展开的面板补读轻量索引。折叠后停止轮询，后台执行器不受浏览器生命周期影响。
  useEffect(() => {
    if (!open || !visibility) return
    const timer = setInterval(() => { if (!document.hidden) void load() }, 12000)
    return () => clearInterval(timer)
  }, [open, load, visibility])

  const visible = runs.filter((run) => inConsolePage(run, page))
  const active = visible.find((run) => run.id === selected) ?? (!selected || page === '测试' || page === '构建' ? visible[0] : undefined)
  // 首次查看日志时固定默认任务，避免新任务插入列表首位时覆盖正在阅读的输出。
  useLayoutEffect(() => {
    if (open && active && active.id !== selected && page !== '运行' && page !== '终端') setSelected(active.id)
  }, [active, selected, open, page])
  const canStop = useExecutionScope(JSON.stringify([id, active?.id, page, visibility]), open && active?.status === 'running' && !readError)
  // 折叠后即使再次打开同一任务，也必须由用户重新发起重跑预览。
  useLayoutEffect(() => { if (!open) setReplay(undefined) }, [open])

  /** 以 run（确认时选定的运行）请求停止，无返回值。确认弹窗持有原运行标识，切换任务不会把停止指令发给另一任务。 */
  function stop(run: ScriptRun) {
    if (!canStop() || !windowScope.isCurrent()) return
    confirm({ title: '停止 ' + run.name + '？', description: '将终止本次命令的进程组。关闭或折叠控制台会保留进程。', confirmLabel: '停止命令',
      // 确认框可能比任务面板活得更久。只有当前运行和授权都未改变时才发送一次请求。
      onConfirm: async () => {
        if (!canStop() || !windowScope.isCurrent()) return
        setStopping(run.id)
        try { await scriptsApi.stop(id, run.id) }
        catch (cause) { notify(cause instanceof Error ? cause.message : '停止请求失败', true) }
        finally { setStopping(''); void load() }
      } })
  }

  return <section aria-label="项目控制台" className={docked
    ? 'flex min-h-0 min-w-0 flex-col border-t border-hairline bg-surface text-[12px] shadow-[0_-1px_3px_rgb(15_23_42/0.04)]'
    : 'min-w-0 rounded-lg border border-hairline bg-surface text-[12px] shadow-sm'}>
    <div className="flex min-h-9 shrink-0 items-center gap-1 px-2 sm:px-3">
      <button type="button" className="ui-btn ui-btn-ghost h-7 shrink-0" aria-expanded={open} title={open ? '折叠控制台，保留运行' : '展开控制台'}
        onClick={() => { if (!open) void load(); setMode(open ? 'folded' : 'open') }}>
        {open ? <ChevronDown size={14} /> : <ChevronUp size={14} />} 控制台
        {!!running && <span className="text-tone-info">{running} 运行中</span>}
      </button>
      {mode !== 'closed' && <nav className="flex min-w-0 flex-1 gap-1 overflow-x-auto" aria-label="控制台视图">
        {consolePages.map((item) => <button key={item} type="button" aria-pressed={open && page === item}
          className={'ui-btn h-7 shrink-0 ' + (open && page === item ? 'bg-tone-info-soft text-tone-info' : 'ui-btn-ghost text-muted')}
          onClick={() => { setPage(item); setMode('open'); if (!open) void load() }}>{item}</button>)}
      </nav>}
      {mode !== 'closed' && <button type="button" className="ui-btn ui-btn-ghost h-7 px-2" aria-label="关闭控制台，保留任务"
        onClick={() => setMode('closed')}><X size={14} /></button>}
    </div>
    {open && <div className={'flex h-[min(42vh,430px)] min-w-0 flex-col overflow-auto border-t border-hairline-soft ' + (docked ? 'min-h-0' : 'min-h-48')}>
      {readError && <Notice tone="error">{readError}</Notice>}
      {page === '终端' ? (visibility > 0 && <TerminalPage key={visibility} project={project} />) : <>
        <div className="flex shrink-0 items-center gap-2 overflow-x-auto px-3 py-1.5">
          <button type="button" className="ui-btn ui-btn-ghost h-7 px-2" title="重新读取任务和日志"
            onClick={() => { void load(); setRefresh((n) => n + 1) }}><RefreshCw size={13} /></button>
          <select className="ui-input h-7 min-w-28 max-w-sm flex-1" aria-label="查看任务" value={active?.id ?? ''}
            onChange={(event) => setSelected(event.target.value)}>
            {!active && <option value="" disabled>选择任务</option>}
            {visible.map((item) => <option key={item.id} value={item.id}>{statuses[item.status]} · {item.name} · {relTime(item.started_at)} · {item.id.slice(0, 6)}</option>)}
          </select>
          {active && <>
            <span className="shrink-0 text-muted">{fmtDuration(active.started_at, active.finished_at)} {active.timed_out && ' · 超时'}
              {active.status !== 'running' && ' · 退出码 ' + active.exit_code}
              {active.matches != null && ' · ' + (active.match_truncated ? '保留部分' : '') + '匹配 ' + active.matches + ' 行'}</span>
            {active.status === 'running' ? <button type="button" className="ui-btn h-7 shrink-0" disabled={!!stopping || !!readError} onClick={() => stop(active)}>
              <Square size={12} /> 停止</button> : active.local_ci ? <span className="text-xs text-muted">请从本地 CI 或 Git 重新检查</span> : <button type="button" className="ui-btn h-7 shrink-0" disabled={!project.local_dir || !!readError || project.archived}
                onClick={() => setReplay(active)}><RotateCcw size={12} />{active.workflow ? '回到工作流' : '重新运行'}</button>}
          </>}
        </div>
        {page === '运行' ? <div className="min-h-0 flex-1 overflow-auto px-3">
          {visible.map((run) => <button className="flex w-full items-center gap-3 border-t border-hairline-soft py-2 text-left hover:bg-tone-info-soft/40" type="button"
            key={run.id} onClick={() => show(run.id)}>
            <span className={run.status === 'error' ? 'text-tone-warn' : 'text-muted'}>{statuses[run.status]}</span>
            <strong className="max-w-40 truncate">{run.name}</strong>
            <span className="min-w-0 flex-1 truncate font-mono">{run.worktree || run.dir} {run.port ? '· PORT ' + run.port : ''} · {run.command}</span>
            <span>{relTime(run.started_at)}</span>
          </button>)}
          <p className="py-2 text-muted">保留运行中的任务和最近 10 条结束记录。重启宿主后清空，折叠和关闭不影响执行。</p>
        </div> : active && visibility > 0 ? <LogView key={active.id} run={active} page={page} logs={logs} refresh={refresh} reload={load} />
          : <p className="p-4 text-muted">{selected && !runs.some((row) => row.id === selected) ? '该任务已被清理或暂时不可用，请选择其他任务。' : '没有匹配的运行记录。测试和构建按任务名与命令关键字筛选。'}</p>}
      </>}
    </div>}
    {open && replay && <ConsoleReplay key={replay.id} run={replay} select={show} close={() => setReplay(undefined)} />}
  </section>
}

/** 接收 project（当前绑定），返回独立授权的本机终端入口。无图形会话或终端不可用时给出说明，不尝试启动其他程序。 */
function TerminalPage({ project }: { project: HubProject }) {
  const { notify } = useShell()
  const [ready, setReady] = useState(false)
  const [reason, setReason] = useState('正在探测本机终端…')
  const [busy, setBusy] = useState(false)
  const pending = useRef<AbortController | null>(null)
  useResourceSuspension(() => pending.current?.abort())
  // 探测与预览共用面板生命周期。离开终端页立即取消，迟到的目录不能再弹出系统确认。
  useLayoutEffect(() => {
    const controller = new AbortController()
    pending.current = controller
    void openApi.openers(controller.signal).then(({ display, openers }) => {
      if (controller.signal.aborted) return
      if (!display || !openers.some((item) => item.kind === 'terminal')) setReason('执行设备没有图形会话或可用的终端程序。')
      else setReady(true)
    }, () => { if (!controller.signal.aborted) setReason('无法读取本机终端，请检查设备连接。') })
    return () => { controller.abort(); pending.current = null }
  }, [])

  /** 无参数，返回一次独立终端授权完成信号。拒绝或失败后不自动重开。 */
  async function launch() {
    const signal = pending.current?.signal
    if (!signal || signal.aborted || busy || !ready || document.hidden) return
    setBusy(true)
    try {
      if (await openApi.terminal(project.id, project.local_dir, undefined, signal) && !signal.aborted) notify('已在执行设备打开终端')
    } catch (cause) { if (!signal.aborted) notify(cause instanceof Error ? cause.message : '终端启动失败', true) }
    finally { setBusy(false) }
  }
  return <div className="grid justify-items-start gap-3 break-all p-4">
    <strong>本机终端</strong>
    <span>{project.local_dir || '请先绑定本机目录'}</span>
    <p className="text-muted">{ready ? '每次单独确认启动目录。不会继承运行配置的变量，也不会把日志或命令写入终端。' : reason}</p>
    <button type="button" className="ui-btn" disabled={!ready || busy || !project.local_dir} onClick={() => void launch()}><Terminal size={14} /> 打开终端</button>
  </div>
}

/** 日志缓存按项目和运行标识隔离。只在当前任务挂载读取器，后台任务的完整尾部由后端保留。 */
interface LogProps { run: ScriptRun; page: ConsolePage; logs: Map<string, ConsoleLog>; refresh: number; reload: () => Promise<void> }

/** 以运行、页签、任务缓存、刷新序号与索引刷新函数渲染安全日志。失败保留最后完整行和位置以便重连。 */
function LogView({ run, page, logs, refresh, reload }: LogProps) {
  const { notify } = useShell()
  const diag = useAIDiagnose()
  const [log, setLog] = useState(() => logs.get(run.id) ?? emptyLog())
  const state = useRef(log)
  const box = useRef<HTMLDivElement>(null)
  const [error, setError] = useState('')
  const [editors, setEditors] = useState<Opener[]>([])
  const [editor, setEditor] = useState('')
  const [files, setFiles] = useState(false)
  const issues = page === '问题'

  /** 接收 next（新视图），同步保存游标及搜索条件，无返回值。读取循环与用户输入共享最新状态，防止旧闭包覆盖暂停选择。 */
  const update = useCallback((next: ConsoleLog) => {
    state.current = next
    logs.set(run.id, next)
    setLog(next)
  }, [logs, run.id])

  // 布局清理早于新任务绘制，避免旧请求在切换或关闭后写回已被淘汰的缓存。
  useLayoutEffect(() => {
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    /** 无参数，返回一次增量读取的完成信号。只在前次请求结束后再排队，失败停止并等待显式重读。 */
    async function read() {
      try {
        if (document.hidden || controller.signal.aborted) return
        const response = await scriptsApi.output(run.id, state.current.offset, run.project_id, controller.signal)
        if (controller.signal.aborted) return
        if (response.run.id !== run.id || response.run.project_id !== run.project_id) throw new Error('运行记录归属变化')
        const next = appendLog(state.current, response)
        if (next.finished || response.output || response.truncated) update(next)
        setError('')
        if (!next.finished) timer = setTimeout(read, 850)
        else if (run.status === 'running') void reload()
      } catch (cause) {
        if (!controller.signal.aborted) setError(cause instanceof Error ? cause.message : '日志读取中断')
      }
    }
    void read()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [run.id, run.project_id, run.status, refresh, update, reload])

  const result = useMemo(() => consoleLines(log.text, log.search, issues), [log.text, log.search, issues])
  const locating = (issues || files) && result.total > 0
  useEffect(() => {
    if (!locating) return
    let live = true
    void openApi.openers().then(({ openers, display }) => {
      if (!live) return
      const allowed = display ? openers.filter((app) => app.kind === 'editor' && ['code', 'cursor', 'subl', 'zed', 'idea', 'goland', 'webstorm'].includes(app.id)) : []
      setEditors(allowed)
      setEditor((old) => allowed.some((app) => app.id === old) ? old : allowed[0]?.id ?? '')
    }, () => { if (live) { setEditors([]); setEditor('') } })
    return () => { live = false }
  }, [locating])
  useLayoutEffect(() => {
    const node = box.current
    if (node) node.scrollTop = log.paused ? state.current.scroll : node.scrollHeight
  }, [result, log.paused, locating])

  /** 接收 path（相对路径）及 line（行号），只在用户点选后请求服务端核对和定位，返回完成信号。 */
  async function locate(path: string, line: number) {
    try { await scriptsApi.locate(run.project_id, run.id, editor, path, line) }
    catch (cause) { notify(cause instanceof Error ? cause.message : '无法定位文件', true) }
  }

  /** 无参数、无返回值。只导出本页已脱敏筛选结果，使用运行标识命名，避免把命令或路径写入下载文件名。 */
  function download() {
    const url = URL.createObjectURL(new Blob([result.text], { type: 'text/plain;charset=utf-8' }))
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = 'project-' + run.id + '.log'
    anchor.click()
    URL.revokeObjectURL(url)
  }

  return <>
    {error && <Notice tone="error">{error} · 点击刷新重连</Notice>}
    <div className="flex shrink-0 items-center gap-1 overflow-x-auto whitespace-nowrap px-3 pb-1.5">
      <input className="ui-input h-7 min-w-32 flex-1" aria-label="搜索当前任务日志" placeholder={issues ? '搜索问题' : '搜索当前日志'}
        value={log.search} onChange={(event) => update({ ...state.current, search: event.target.value, scroll: 0 })} />
      <span className="px-1 text-muted">{result.count} 行 · 已脱敏</span>
      <button type="button" className="ui-btn h-7" aria-pressed={log.paused} onClick={() => update({ ...state.current, paused: !log.paused, scroll: box.current?.scrollTop ?? 0 })}>
        {log.paused ? <><Play size={12} /> 恢复跟随</> : <><Pause size={12} /> 暂停跟随</>}</button>
      {!issues && !!result.total && <button type="button" className="ui-btn h-7" aria-pressed={files} onClick={() => setFiles(!files)}>位置 {result.total}</button>}
      <button type="button" className="ui-btn h-7 px-2" title="复制已脱敏的可见结果" disabled={!result.text}
        onClick={() => void copyText(result.text).then((ok) => notify(ok ? '已复制脱敏日志' : COPY_FAILED, !ok))}><Copy size={13} /></button>
      <button type="button" className="ui-btn h-7 px-2" title="下载已脱敏的可见结果" disabled={!result.text} onClick={download}><Download size={13} /></button>
      {run.status === 'error' && !log.truncated && <AIDiagnoseTrigger projectId={run.project_id} payload={{ source: 'script', run_id: run.id }}
        busy={diag.busy} onStart={(url, body) => void diag.start(url, body)} />}
    </div>
    {log.truncated && <div className="px-3 pb-1 text-tone-warn">日志已截断，仅显示保留的完整尾部（设备 1 MiB，面板最多 40 万字符）。</div>}
    {locating && <div className="flex shrink-0 items-center gap-2 overflow-x-auto whitespace-nowrap px-3 pb-1.5">
      {editors.length ? <select className="ui-input h-7" aria-label="定位编辑器" value={editor} onChange={(event) => setEditor(event.target.value)}>
        {editors.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}
      </select> : <span>本机没有可用的行号编辑器</span>}
      {result.total > 100 && <span>最近 100 处</span>}
      {result.locations.map((loc, index) => <button type="button" key={index} className="ui-btn h-7" disabled={!editor}
        title={loc.label} onClick={() => void locate(loc.path, loc.line)}>{loc.path}:{loc.line}</button>)}
    </div>}
    <div ref={box} tabIndex={0} aria-label="当前任务输出" onScroll={(event) => {
      const node = event.currentTarget
      const current = state.current
      // 手动上翻时暂停跟随，继续读取增量。保存位置不引起每个滚动事件重绘。
      const next = { ...current, scroll: node.scrollTop }
      if (!current.paused && node.scrollHeight - node.scrollTop - node.clientHeight > 40) update({ ...next, paused: true })
      else { state.current = next; logs.set(run.id, next) }
    }} className="min-h-20 flex-1 overflow-auto bg-[#0d1117] p-3 font-mono text-[11.5px] leading-relaxed text-[#c9d1d9]">
      <pre className="whitespace-pre-wrap break-all">{result.text || (issues ? '未发现匹配的问题行。' : log.finished ? '没有匹配的日志行。' : '等待完整输出行…')}</pre>
    </div>
    {diag.open && <div className="max-h-40 shrink-0 overflow-auto p-3"><AIDiagnosePanel open={diag.open} busy={diag.busy} text={diag.text} err={diag.err} onClose={diag.close} /></div>}
  </>
}
