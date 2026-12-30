/** 合并请求检出仅在当前窗口持有批准。后台、撤权、目录切换或改名均需重新核对，不保存到设备草稿。 */
import { useLayoutEffect, useRef, useState } from 'react'
import { collabApi, type GitStatus, type HubProject, type PlatformCapabilities, type RemotePR } from './api'
import { verifyCheckoutPreview, verifyCheckoutReceipt, type CheckoutPreview } from './checkoutReceipt'
import { Dialog, Field, Notice } from './runtime'
import { useGitWriteAccess } from './useGitWriteAccess'
import { useResourceSuspension } from './useResourceVisibility'

type Props = {
  project: HubProject; pr: RemotePR; caps: PlatformCapabilities | null
  close: () => void; saved: (status: GitStatus, project: HubProject) => void
}

/** 接收 project（HubProject）、pr（RemotePR）、caps（平台信息）及 close、saved（关闭与回执回调）。
 * 返回本机检出对话框。第一次只检查默认名称，改名后手工预览；执行失败保留分支名，必须重新预览。 */
export function CheckoutDialog({ project, pr, caps, close, saved }: Props) {
  const access = useGitWriteAccess(project)
  const [branch, setBranch] = useState((caps?.provider === 'gitlab' ? 'mr-' : 'pr-') + pr.number)
  const [plan, setPlan] = useState<CheckoutPreview>()
  const [busy, setBusy] = useState<'' | 'preview' | 'apply'>('')
  const [error, setError] = useState('')
  const pending = useRef<AbortController | null>(null)
  const writing = useRef(false)

  /** 无参数和返回值。先作废预览、再关闭界面，避免离线恢复或标签切回时重新使用旧确认。 */
  function dismiss() {
    pending.current?.abort()
    close()
  }
  useResourceSuspension(dismiss)

  /** 无参数，返回只读核对的异步结果。取消与卸载后的返回直接丢弃，其余异常显示给用户。 */
  async function inspect() {
    if (!access.isCurrent() || document.hidden || writing.current || !pr.source_key || !pr.head_sha || !branch.trim()) return
    pending.current?.abort()
    const ctl = new AbortController()
    pending.current = ctl
    const target = { source_key: pr.source_key, head_sha: pr.head_sha, new_branch: branch.trim() }
    setPlan(undefined)
    setBusy('preview')
    setError('')
    try {
      const view = await collabApi.previewCheckout(project.id, pr.number, target, ctl.signal)
      if (ctl.signal.aborted || !access.isCurrent()) return
      verifyCheckoutPreview(project.id, pr.number, target, view)
      setPlan(view)
    } catch (reason) {
      if (!ctl.signal.aborted) setError(reason instanceof Error ? reason.message : '无法核对工作树，请刷新后再试')
    } finally {
      if (!ctl.signal.aborted) setBusy('')
    }
  }

  // 对话框只对应一次选中的评审。项目或账号切换由父组件卸载，改名不会触发按键级别的 Git 查询。
  useLayoutEffect(() => {
    void inspect()
    return () => pending.current?.abort()
  }, [])

  /** 无参数，返回检出的异步结果。提交后立即消费预览，只在原窗口处理回执，不通过取消请求猜测已回滚。 */
  async function apply() {
    const session = pending.current
    if (!plan || !session || session.signal.aborted || !access.isCurrent() || document.hidden ||
      writing.current || plan.new_branch !== branch.trim()) return
    writing.current = true
    setBusy('apply')
    setPlan(undefined)
    setError('')
    try {
      const result = await collabApi.checkoutPR(plan)
      if (session.signal.aborted || !access.isCurrent()) return
      verifyCheckoutReceipt(plan, result)
      saved(result.status, result.project)
    } catch (reason) {
      if (!session.signal.aborted) setError(reason instanceof Error ? reason.message : '检出结果未知，请核对本机状态')
    } finally {
      writing.current = false
      if (!session.signal.aborted) setBusy('')
    }
  }

  return <Dialog title={'检出 #' + pr.number + ' 到新分支'} description={pr.title}
    onClose={() => { if (!writing.current) dismiss() }} footer={<>
      <button type="button" className="ui-btn" disabled={busy === 'apply'} onClick={dismiss}>取消</button>
      <button type="button" className="ui-btn ui-btn-primary" disabled={!!busy || !branch.trim() || !access.available}
        onClick={() => void (plan ? apply() : inspect())}>
        {busy ? busy === 'apply' ? '检出中…' : '正在核对…' : plan ? '创建并切换' : '重新预览'}
      </button>
    </>}>
    <div className="space-y-3">
      <p className="break-all text-[13px] text-muted">{caps?.repo_path} · {pr.source_branch} · <code>{pr.head_sha?.slice(0, 12)}</code></p>
      <Field label="新分支名" hint="已有分支和未提交改动都会保留，不自动储藏">
        <input className="ui-input font-mono" value={branch} disabled={!!busy} autoFocus
          onChange={event => { setBranch(event.target.value); setPlan(undefined); setError('') }} />
      </Field>
      {plan && <p className="break-all text-sm">从 {plan.from_branch || '游离提交'} <code>{plan.from_head.slice(0, 12)}</code>
        {' 切换到 '}{plan.new_branch} <code>{plan.head_sha.slice(0, 12)}</code></p>}
      {error && <Notice tone="error">{error}</Notice>}
    </div>
  </Dialog>
}
