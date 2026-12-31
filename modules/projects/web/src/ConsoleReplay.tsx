/** 从控制台申请全新批准。旧日志只能提供运行标识，不能携带参数、临时值、流程依赖或启动凭据。 */
import { useEffect, useRef, useState } from 'react'
import { Dialog, Notice, useLiveEvent } from './runtime'
import { scriptsApi, type ProfilePreview, type ProfileRuntime, type ScriptRun } from './api'
import { ProfileInputs, ProfileScope } from './ProfileInputs'
import { ProfileSummary } from './RunProfiles'
import { FlowDialog } from './TaskFlows'
import { useResourceSuspension, useResourceWindow } from './useResourceVisibility'
import { listTrees, previewTree, applyTree, type TreePreview } from './worktrees'

/** 运行回执由父级按项目切换。审批窗口不能直接操作旧任务。 */
interface Props { run: ScriptRun; close: () => void; select: (id: string) => void }

/** 接收 run（已结束的运行）和关闭与选中回调，返回当前定义的审核弹窗。工作流只能从整体执行入口重新选择。 */
export function ConsoleReplay({ run, close, select }: Props) {
  const [scope, setScope] = useState<Awaited<ReturnType<typeof scriptsApi.replay>>>()
  const [tree, setTree] = useState<TreePreview>()
  const [review, setReview] = useState<{ data: ProfilePreview; runtime: ProfileRuntime }>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const sending = useRef(false)
  const [revision, setRevision] = useState(0)
  const [checked, setChecked] = useState(0)
  const revoked = useRef(false)
  const project = run.project_id
  const managed = run.workflow && (run.workflow_owner || project)
  const page = useResourceWindow()
  // 仅关闭重跑确认。工作流自己清除临时变量，保留便携定义的编辑草稿。后台已有任务仍由宿主负责。
  useResourceSuspension(() => { if (!managed) close() })

  // 同步可能先于重跑范围返回。先登记事件代次，取得原始版本后再校验，不能把新版本和旧输入拼接起来。
  // 工作流由 FlowDialog 校验每个引用，普通命令没有运行配置版本，不额外读取变量。
  useLiveEvent(event => {
    if (!managed && run.script_id.startsWith('profile:') && (event.type === 'projects.changed' || event.type === 'reset')) {
      setRevision(value => value + 1)
    }
  })
  const checking = !!scope?.profile && revision !== checked
  useEffect(() => {
    if (!checking || !scope?.profile || !scope.version) return
    const controller = new AbortController()
    const runtime = review?.runtime
    // 只传原始身份和目录，不发送保存补丁、临时值或批准。读取接口要求该版本仍是唯一有效分支。
    // 无关配置变化时保留用户输入。改版、分支、移除或无法核实时销毁批准，并阻止在途预览重新打开它。
    const root = runtime?.root ?? run.worktree ?? ''
    void scriptsApi.profileInputs(project, scope.profile, scope.version, root, undefined, undefined, controller.signal).then(result => {
      if (controller.signal.aborted) return
      // 批准绑定用户最终选择的工作树。版本没变但目录身份或设备变量已改变时，同样不能继续使用旧批准。
      if (!result.base || (runtime && result.base !== runtime.base)) throw new Error('本机输入已变化')
      setChecked(revision)
    }).catch(() => {
      if (controller.signal.aborted) return
      revoked.current = true
      setScope(undefined)
      setReview(undefined)
      setError('无法核实原运行配置，已清除本次输入与批准。请关闭后重新核对。')
    })
    // 后续事件和组件卸载均使这次读取失效，迟到的错误不能撤销新一轮已核实的输入。
    return () => controller.abort()
  }, [checking, revision, scope, project, run.worktree, review])

  // 重挂载仅重新申请预览，任何真正的执行都必须经过下方独立的确认按钮。
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    /** 无参数，返回异步预览完成状态。目录移除、版本失效或命令消失时拒绝，不能改用项目根执行。 */
    async function read() {
      if (managed) return
      if (run.worktree && !run.script_id.startsWith('profile:')) {
        const catalog = await listTrees(project, signal)
        const current = catalog.rows.find((row) => row.path === run.worktree)
        if (!current) throw new Error('原工作树已不可用')
        // 用同一份清单定位工作树并核对预览回执，防止旧日志里的路径已被另一分支复用时误批命令。
        const result = await previewTree(project, catalog, { action: 'run', script_id: run.script_id,
          tree: { path: current.path, branch: current.branch, head: current.head } }, signal)
        if (!signal.aborted) setTree(result)
      } else {
        const result = await scriptsApi.replay(project, run.id)
        if (!signal.aborted) setScope(result)
      }
    }
    void read().catch((cause) => {
      if (!signal.aborted) setError(cause instanceof Error ? cause.message : '无法重新预览命令')
    })
    return () => controller.abort()
  }, [run.id, run.script_id, run.worktree, project, managed])

  /** 接收 runtime（仅在配置预检时传入）。返回异步完成信号，首次预检不能启动，重复确认和网络重发均不允许。 */
  async function submit(runtime?: ProfileRuntime) {
    if (sending.current || checking || revoked.current || !page.isCurrent()) return
    sending.current = true
    setBusy(true)
    setError('')
    try {
      let id: string | undefined
      if (scope?.profile && scope.version) {
        const result = await scriptsApi.launchProfile(project, scope.profile, scope.version, review?.data.token, runtime ?? review?.runtime)
        if (!page.isCurrent() || revoked.current) return
        if (runtime && result.preview) {
          setReview({ data: result.preview, runtime })
          return
        }
        id = result.run?.id
      } else if (tree) id = await applyTree(project, tree)
      else if (scope?.token) id = (await scriptsApi.replay(project, run.id, scope.token)).run?.id
      if (!page.isCurrent()) return
      if (!id) throw new Error('未取得启动回执，请刷新运行列表核对')
      select(id)
      close()
    } catch (cause) {
      if (!page.isCurrent() || revoked.current) return
      setError(cause instanceof Error ? cause.message : '操作失败，请重新核对')
      if (!runtime) { setScope(undefined); setReview(undefined); setTree(undefined) }
    } finally {
      sending.current = false
      setBusy(false)
    }
  }

  if (managed) return <FlowDialog project={managed} enabled select={(id) => { if (managed === project) select(id) }} close={close} />
  if (scope?.profile && scope.version && !review) return <ProfileInputs project={project} id={scope.profile} version={scope.version}
    initialRoot={run.worktree} busy={busy || checking} issue={error} preview={(runtime) => void submit(runtime)} close={close} />
  const ready = !!(tree || review || scope?.token)
  return <Dialog title="重新运行前核对" description="使用当前设备重新读取的命令和变量。此前的临时输入与批准已失效。"
    onClose={() => { if (!busy) close() }} footer={<>
      <button type="button" className="ui-btn" disabled={busy} onClick={close}>取消</button>
      <button type="button" className="ui-btn ui-btn-primary" disabled={busy || checking || !ready} onClick={() => void submit()}>确认运行一次</button>
    </>}>
    <div className="grid gap-2 break-all text-[13px]">
      {error && <Notice tone="error">{error}</Notice>}
      {!ready && !error && '正在重新读取执行范围…'}
      {review ? <><ProfileSummary value={review.data.definition} /><ProfileScope data={review.data} /></> : ready && <>
        <span>上次命令</span><code>{run.command}</code>
        <span>本次命令</span><code>{tree?.plan.command ?? scope?.command}</code>
        <span>目录 {tree?.plan.tree.path ?? scope?.directory}</span>
        {tree && <span>{tree.plan.tree.branch} · {tree.plan.tree.head} · 端口 {tree.plan.port || '未指定'}</span>}
        {scope?.has_env && <span>引用自定义变量，子进程输出将隐藏。</span>}
      </>}
    </div>
  </Dialog>
}
