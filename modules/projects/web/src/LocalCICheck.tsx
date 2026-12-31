/** 项目本地 CI 按次选择。选择状态由当前对话框持有，关闭后不保存授权，不修改用户的 Git 钩子。 */
import { useLayoutEffect, useRef, useState } from 'react'
import { api, CAP, Dialog, Notice, useCapability } from './runtime'
import { scriptsApi, type HubProject, type Script, type ScriptRun } from './api'
import { useResourceWindow } from './useResourceVisibility'
import { appendLog, emptyLog, logTail } from './consoleModel'
import { checkScripts, matchesCheckPreview, matchesCheckResult, matchesCheckRun, type CheckPurpose, type CheckView } from './localCIEvidence'
import { useGitWriteAccess } from './useGitWriteAccess'

/** 历史预览在窗口隐藏后卸载。只保留已启动的运行和比对依据，禁止把票据、日志或通过状态带入新窗口。 */
export type CheckResume = { scope: string; run: ScriptRun; original: CheckView; rows: Script[] }
type Props = {
  project: HubProject; purpose: CheckPurpose; history?: string; busy?: boolean
  resume?: CheckResume; remember?: (info: CheckResume | undefined) => void
  // undefined 表示用户未启用，空串表示已经启用但尚未通过。只有有效的运行标识才能放行写入。
  value?: string; change?: (id: string | undefined) => void
}

/** 以项目和步骤定位本机接口，body 为脚本或运行的引用，signal 仅取消读取。返回响应或拒绝，写操作超时不重发。 */
function request<T>(project: string, step: 'list' | 'preview' | 'launch' | 'result', body: object, signal?: AbortSignal) {
  return api<T>('/api/projects-hub/' + encodeURIComponent(project) + '/ci/check/' + step, {
    method: 'POST', body: JSON.stringify(body), cache: 'no-store', timeoutMs: 25000, signal,
  })
}

/** 接收 Props 中的单次选择和项目，返回本机检查开关。权限缺失时保留已开启的阻断，避免静默绕过检查。 */
export function LocalCICheck(props: Props) {
  const cap = useCapability(CAP.projectScripts)
  const manual = props.purpose === 'manual'
  const enabled = manual || props.value !== undefined
  const scope = JSON.stringify([props.project.id, props.project.local_dir, props.project.git_account_id,
    props.project.repo_remote, props.history, props.purpose])
  // 勾选检查后撤权仍应阻断 Git 操作。清除上次通过的运行号，保留勾选，避免恢复权限时直接沿用。
  useLayoutEffect(() => {
    if (!cap.available || !enabled || (props.resume && props.resume.scope !== scope)) {
      if (props.value) props.change?.('')
      if (props.resume) props.remember?.(undefined)
    }
  }, [cap.available, enabled, props.value, props.change, props.resume, props.remember, scope])
  if (!props.project.local_dir && manual) return <p className="text-xs text-muted">绑定本机 Git 工作树后可运行本地检查。</p>
  return <fieldset disabled={props.busy} className="min-w-0 space-y-2 rounded-lg border border-line p-3 text-sm">
    {manual ? <strong>本地 CI</strong> : <label className="flex items-center gap-2">
      <input type="checkbox" checked={enabled} disabled={!enabled && !cap.available}
        onChange={e => props.change?.(e.target.checked ? '' : undefined)} />
      本次{props.purpose === 'push' ? '推送' : '提交'}前运行本地检查
    </label>}
    {!cap.available ? <span className="text-xs text-muted">{cap.reason || '需要项目脚本权限'}</span>
      : enabled && <CheckSession key={scope} scope={scope} {...props} />}
  </fieldset>
}

/** 以 Props 的项目、用途和历史摘要及 scope（string，当前会话范围）创建运行会话，返回预览、授权、日志与复核结果。网络失败只允许显式重试。 */
function CheckSession({ project, purpose, history, change, scope, resume, remember }: Props & { scope: string }) {
  // 相同项目重新预览也可能产生不同的历史摘要。仅允许恢复相同用途、绑定和预览下的原进程，仍须重新查询结果。
  const restored = resume?.scope === scope ? resume : undefined
  const [rows, setRows] = useState<Script[] | undefined>(restored?.rows)
  const [selected, setSelected] = useState(restored?.run.script_id ?? '')
  const [view, setView] = useState<CheckView>()
  const [original, setOriginal] = useState<CheckView | undefined>(restored?.original)
  const [run, setRun] = useState<ScriptRun | undefined>(restored?.run)
  const [output, setOutput] = useState('')
  const [pending, setPending] = useState(false)
  const [passed, setPassed] = useState(false)
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  const [revision, setRevision] = useState(0)
  const lifetime = useRef<AbortController | null>(null)
  const sending = useRef(false)
  const running = run?.status === 'running'
  const id = project.id
  const runID = run?.id
  const page = useResourceWindow()
  const { visibility } = page

  // 窗口恢复后只复查仍在控制台的运行。先撤销旧放行结果，不能在轮询完成前提交，也不重发启动请求。
  useLayoutEffect(() => {
    change?.('')
    setPassed(false)
    setView(undefined)
    setPending(false)
    setOutput('')
    setError('')
  }, [change, visibility])
  useLayoutEffect(() => {
    if (!visibility) return
    const ctl = new AbortController()
    lifetime.current = ctl
    // 运行复核与脚本列表共享服务端仓库锁，恢复同一运行时不并发请求列表。
    if (runID) return () => ctl.abort()
    setRows(undefined)
    setError('')
    /** 无参数，异步读取当前窗口的短脚本列表。校验或读取失败仅提示当前窗口，不自动重试。 */
    async function loadScripts() {
      if (ctl.signal.aborted) return
      try {
        const list = await request<Script[]>(id, 'list', {}, ctl.signal)
        if (ctl.signal.aborted) return
        const available = checkScripts(list)
        setRows(available)
        setSelected(old => available.some(row => row.id === old) ? old : '')
      } catch (reason) {
        if (!ctl.signal.aborted) setError(reason instanceof Error ? reason.message : '无法读取脚本')
      }
    }
    // 同一次渲染可能先挂载再清理旧会话。等同步清理结束再请求，避免被取消的列表仍占用服务端仓库锁。
    queueMicrotask(loadScripts)
    return () => ctl.abort()
    // 运行号变化时沿用当前窗口的请求信号。列表只在首次进入、恢复或手动重读时加载，避免抢占预览的仓库锁。
  }, [id, retry, visibility])

  /** 接收 next（脚本标识），清除所有旧结果，无返回值。切换选择和重试先关闭 Git 确认按钮。 */
  function reset(next: string) {
    change?.('')
    remember?.(undefined)
    setOriginal(undefined)
    setSelected(next)
    setPassed(false)
    setView(undefined)
    setRun(undefined)
    setOutput('')
    setError('')
  }

  /** 接收 launch（是否批准预览），返回异步完成状态。关闭窗口后忽略旧响应，已启动的进程仍在控制台可见。 */
  async function review(launch: boolean) {
    const script = rows?.find(row => row.id === selected)
    const signal = lifetime.current?.signal
    if (!signal || signal.aborted || !page.isCurrent() || sending.current || running || !rows || !script || (launch && !view?.token)) return
    sending.current = true
    const body = { purpose, history, script_id: selected, token: launch ? view?.token : undefined }
    setPending(true)
    // 预览失败也不能再轮询旧的成功运行，否则会重新放行之前的提交。
    reset(selected)
    try {
      if (launch) {
        const started = await request<ScriptRun>(id, 'launch', body)
        if (signal.aborted || !page.isCurrent()) return
        if (!view || !matchesCheckRun(started, view)) {
          throw new Error('启动记录与所选检查不一致')
        }
        const evidence = { ...view, token: undefined }
        remember?.({ scope, run: started, original: evidence, rows })
        setOriginal(evidence)
        setView(evidence)
        setRun(started)
      } else {
        const plan = await request<CheckView>(id, 'preview', body, signal)
        if (signal.aborted || !page.isCurrent()) return
        if (!matchesCheckPreview(plan, id, purpose, history, script)) {
          setRows(undefined)
          throw new Error('预览与项目、脚本或操作不一致，请重新读取并核对宿主版本')
        }
        setView(plan)
      }
    } catch (reason) {
      if (!signal.aborted && page.isCurrent()) setError((reason instanceof Error ? reason.message : '请求未完成') + (launch ? '。请先核对项目控制台。' : ''))
    } finally {
      sending.current = false
      if (!signal.aborted) setPending(false)
    }
  }

  useLayoutEffect(() => {
    if (!runID || !visibility) return
    const ctl = new AbortController()
    const { signal } = ctl
    let timer: ReturnType<typeof setTimeout> | undefined
    let log = emptyLog()
    /** 无参数，异步读取增量脱敏日志。运行结束只核实一次文件内容，失败保留阻断状态，禁止轮询重新执行脚本。 */
    async function poll() {
      if (!runID || !original || signal.aborted) return
      try {
        const part = await scriptsApi.output(runID, log.offset, id, signal)
        if (signal.aborted || !page.isCurrent()) return
        if (!matchesCheckRun(part.run, original, runID)) {
          throw new Error('日志与所选检查不一致')
        }
        log = appendLog(log, part)
        // 小窗与控制台共享字节游标，只裁剪显示文本，不能把半行带进下一次增量或拆开中文与表情。
        const tail = logTail(log.text, 5000)
        setOutput((log.truncated || tail.length < log.text.length ? '…早期输出已截断\n' : '') + tail)
        setRun(part.run)
        if (part.run.status === 'running') {
          timer = setTimeout(poll, 1200)
          return
        }
        if (part.run.status !== 'success') {
          setError(part.run.timed_out ? '检查超时' : part.run.status === 'cancelled' ? '已停止检查' : '检查失败，退出码 ' + part.run.exit_code)
          return
        }
        const current = await request<CheckView>(id, 'result', { run_id: runID, script_id: selected, purpose, history }, signal)
        if (!signal.aborted && page.isCurrent()) {
          if (!matchesCheckResult(current, original, part.run)) throw new Error('回执与原检查输入不一致，请核对控制台')
          setView(current)
          setPassed(true)
          setError('')
          change?.(runID)
        }
      } catch (reason) {
        if (!signal.aborted) setError(reason instanceof Error ? reason.message : '检查状态未知，请查看控制台')
      }
    }
    // 恢复时也只让本次渲染最终保留的会话读取运行，旧会话在首个网络请求前即检查取消信号。
    queueMicrotask(poll)
    return () => { ctl.abort(); clearTimeout(timer) }
  }, [id, runID, original, selected, purpose, history, change, retry, revision, visibility])

  /** 无参数，重新读取当前输入以复核已有回执，无返回值。等待期间暂时关闭 Git 写入，不重复执行命令。 */
  function recheck() {
    change?.('')
    setPassed(false)
    setOutput('')
    setRevision(old => old + 1)
  }

  /** 无参数，异步请求停止当前运行。取消操作失败只展示错误，最终以进程退出回执为准。 */
  async function stop() {
    if (!runID || !page.isCurrent()) return
    try { await scriptsApi.stop(id, runID) } catch (reason) {
      setError(reason instanceof Error ? reason.message : '停止状态未知')
    }
  }

  return <>
    <p className="text-xs text-muted">只运行已登记的短脚本，不注入自定义变量。限时 10 分钟，不安装钩子。关闭后可在项目控制台停止。</p>
    {rows?.length === 0 ? <p>暂无可用脚本，请先在项目命令中添加不含变量的短脚本。</p>
      : <div className="flex flex-wrap items-center gap-2">
        <select aria-label="本地检查脚本" className="ui-input min-w-0 flex-1" value={selected} disabled={running || pending || !rows}
          onChange={e => reset(e.target.value)}>
          <option value="">选择检查脚本</option>
          {rows?.map(sc => <option key={sc.id} value={sc.id}>{sc.name} · {sc.source} · {sc.dir}</option>)}
        </select>
        <button type="button" disabled={!rows || !selected || running || pending} className="ui-btn" onClick={() => void review(false)}>
          {pending ? '处理中…' : run ? '重新预览' : '预览检查'}</button>
      </div>}
    {view && <div className="space-y-1 break-all rounded bg-surface-sunken p-2 text-xs">
      <code className="block whitespace-pre-wrap">{view.script.command}</code>
      <p>{view.root} · {view.script.dir}</p>
      <p>{view.branch || '游离 HEAD'} · {view.head || '首次提交'}</p>
      {view.target && <p>推送到 {view.target} · {view.destination}</p>}
      <p>Git 可见文件 {view.files} 项 · 工作树 {view.digest.slice(0, 16)} · 忽略文件不计入</p>
      {!run && <button type="button" className="ui-btn" disabled={pending} onClick={() => void review(true)}>授权并运行一次</button>}
    </div>}
    {running && <button type="button" className="ui-btn" onClick={() => void stop()}>检查中 · 停止</button>}
    {passed && <p role="status">检查通过 · {run?.finished_at && new Date(run.finished_at).toLocaleTimeString()}{purpose !== 'manual' && ' · 执行前会再次核对'}
      <button type="button" className="ui-btn ml-2" onClick={recheck}>复核结果</button></p>}
    {run?.status === 'success' && !passed && !error && <p role="status">正在复核工作树…</p>}
    {error && <Notice tone="error">{error}</Notice>}
    {error && (!rows || running || run?.status === 'success') && <button type="button" className="ui-btn" onClick={() => {
      setError('')
      setRetry(v => v + 1)
    }}>重新读取</button>}
    {output && <pre className="max-h-36 overflow-auto whitespace-pre-wrap break-all text-xs">{output}</pre>}
  </>
}

/** 以 project（当前项目）、close（关闭回调）和 push（确认回调）构建单次推送对话框。回执为空时阻断，远端错误由详情页展示。 */
export function PushReview({ project, close, push }: { project: HubProject; close: () => void; push: (run?: string) => void }) {
  const [check, setCheck] = useState<string>()
  const access = useGitWriteAccess(project)
  const sending = useRef(false)
  /** 无参数和返回值。切换窗口先同步撤销旧回调，避免重绘前的点击或连按向平台重复推送。 */
  function confirmPush() {
    if (sending.current || check === '' || !access.isCurrent()) return
    sending.current = true
    close()
    push(check)
  }
  return <Dialog title={'推送到远端 · ' + project.name} onClose={close}
    footer={<>
      <button type="button" className="ui-btn" onClick={close}>取消</button>
      <button type="button" className="ui-btn ui-btn-primary" disabled={!access.available || check === ''} onClick={confirmPush}>确认推送</button>
    </>}>
    <p className="mb-3 break-all">将当前分支「{project.git?.branch || 'HEAD'}」推送到 {project.git?.upstream || '远端仓库'}。</p>
    <LocalCICheck project={project} purpose="push" value={check} change={setCheck} />
  </Dialog>
}
