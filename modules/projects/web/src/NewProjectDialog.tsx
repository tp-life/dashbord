/** 只录入项目名称。表单不加载平台账号、密钥、路径选择器或部署配置，也不在浏览器持久化创建请求。 */
import { useRef, useState, type FormEvent } from 'react'
import { Dialog, Field } from './runtime'
import { projectsApi, type HubProject } from './api'
import { projectAccessDenied } from './projectPages'
import { operationId } from './taskRequests'

/**
 * 接收 onCreated（已确认的项目回调）、onDenied（访问失效回调）及 onClose（关闭回调），返回名称表单。
 * 浏览器断线时保留同一操作号，只有用户明确再次提交才重发。失败不退出、不猜测项目是否写入成功。
 */
export function NewProjectDialog({ onCreated, onClose, onDenied }: {
  onDenied: () => void
  onCreated: (project: HubProject) => void
  onClose: () => void
}) {
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const operation = useRef('')
  const sending = useRef(false)

  /** 接收 event（表单提交事件），返回 Promise<void>。阻止回车和按钮在同一帧重复触发，错误保留在弹窗内。 */
  async function create(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!name.trim() || sending.current) return
    sending.current = true
    setBusy(true)
    setError('')
    try {
      operation.current ||= operationId()
      const project = await projectsApi.createEmpty(name.trim(), operation.current)
      onCreated(project)
    } catch (cause) {
      if (projectAccessDenied(cause)) return onDenied()
      setError(cause instanceof Error ? cause.message : '创建结果未确认，请重试或刷新列表核对。')
    } finally {
      sending.current = false
      setBusy(false)
    }
  }

  /** 无参数、无返回值。等待回执时禁止关闭，避免成功回调打断用户随后打开的其他项目。 */
  function close() {
    if (!sending.current) onClose()
  }

  return (
    <Dialog title="新建空项目" onClose={close} description="先安排任务和里程碑，之后可以在项目详情绑定本机目录。">
      <form className="space-y-4" onSubmit={create}>
        <Field label="项目名称">
          <input autoFocus required aria-label="项目名称" className="ui-input w-full" value={name}
            disabled={busy} onChange={event => setName(event.target.value)} />
        </Field>
        {error && <p role="alert" className="text-[13px] text-tone-warn">{error}</p>}
        <div className="flex flex-wrap justify-end gap-2">
          <button type="button" className="ui-btn" disabled={busy} onClick={close}>取消</button>
          <button type="submit" className="ui-btn ui-btn-primary" disabled={busy || !name.trim()}>
            {busy ? '正在创建…' : '创建并打开计划'}
          </button>
        </div>
      </form>
    </Dialog>
  )
}
