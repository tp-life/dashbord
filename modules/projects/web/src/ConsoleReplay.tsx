/** 从控制台申请全新批准。旧日志只能提供运行标识，不能携带参数、临时值、流程依赖或启动凭据。 */
import { useEffect, useRef, useState } from 'react'
import { Dialog, Notice } from './runtime'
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
  const project = run.project_id
  const managed = run.workflow && (run.workflow_owner || project)
  const page = useResourceWindow()
  // 仅关闭重跑确认。工作流自己清除临时变量，保留便携定义的编辑草稿。后台已有任务仍由宿主负责。
  useResourceSuspension(() => { if (!managed) close() })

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
        const result = await previewTree(project, { base: catalog.base, action: 'run', script_id: run.script_id,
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
    if (sending.current || !page.isCurrent()) return
    sending.current = true
    setBusy(true)
    setError('')
    try {
      let id: string | undefined
      if (scope?.profile && scope.version) {
        const result = await scriptsApi.launchProfile(project, scope.profile, scope.version, review?.data.token, runtime ?? review?.runtime)
        if (!page.isCurrent()) return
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
      setError(cause instanceof Error ? cause.message : '操作失败，请重新核对')
      if (!runtime) { setScope(undefined); setReview(undefined); setTree(undefined) }
    } finally {
      sending.current = false
      setBusy(false)
    }
  }

  if (managed) return <FlowDialog project={managed} enabled select={(id) => { if (managed === project) select(id) }} close={close} />
  if (scope?.profile && scope.version && !review) return <ProfileInputs project={project} id={scope.profile} version={scope.version}
    initialRoot={run.worktree} busy={busy} issue={error} preview={(runtime) => void submit(runtime)} close={close} />
  const ready = !!(tree || review || scope?.token)
  return <Dialog title="重新运行前核对" description="使用当前设备重新读取的命令和变量。此前的临时输入与批准已失效。"
    onClose={() => { if (!busy) close() }} footer={<>
      <button type="button" className="ui-btn" disabled={busy} onClick={close}>取消</button>
      <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !ready} onClick={() => void submit()}>确认运行一次</button>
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
