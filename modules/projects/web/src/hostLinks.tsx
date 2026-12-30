/** 项目侧只通过公开能力打开运维界面。路径输入属于当前设备，不写入偏好、草稿、同步或备份。 */
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useCapabilityAvailable } from '@workbench/shell'
import { CAP, Dialog, Field, Tag, useCapability } from './runtime'
import { getProjectsContext } from './setup'

/** 项目侧只消费三种部署消息。宿主缺少部署模块时保留机器名称、手动输入路径等基础功能。 */
interface DeploymentActions {
  'deploy.show_host.v1': { req: { host_id: string; name: string }; res: Record<string, never> }
  'deploy.pick_path.v1': { req: { initial_path?: string; allow_file?: boolean; title?: string }; res: { path: string | null } }
  'deploy.open_service_editor.v1': { req: { mode: 'create' }; res: { project_id: string | null } }
}

type C<K extends keyof DeploymentActions> = DeploymentActions[K]

/**
 * 接收版本化能力名与对应请求，返回该操作的异步响应。缺失、停用、超时或拒绝时返回失败。
 * 选择文件和创建服务都需等待用户操作，使用与宿主对话框一致的长超时，不自动重试。
 */
function call<K extends keyof DeploymentActions>(id: K, req: C<K>['req']): Promise<C<K>['res']> {
  const ctx = getProjectsContext()
  if (!ctx) return Promise.reject(new Error('部署未开启'))
  return ctx.capabilities.call<C<K>['req'], C<K>['res']>(id, req, { timeoutMs: 24 * 3600_000 })
}

/** 接收可选机器标识、名称和样式，返回链接或文本。能力不可用时保持只读，点击失败不重复跳转。 */
export function HostLink({ hostId, name, className }: { hostId?: string; name?: string; className?: string }) {
  const linked = useCapabilityAvailable('deploy.show_host.v1')
  if (!hostId || !name) return <span className={className}>{name || '（机器已删除）'}</span>
  if (!linked) return <span className={className}>{name}</span>
  return (
    <button
      type="button"
      title="在 项目 · 机器 中查看"
      onClick={(e) => {
        e.stopPropagation()
        void call('deploy.show_host.v1', { host_id: hostId, name }).catch(() => {})
      }}
      className={`text-left hover:text-tone-info hover:underline ${className || ''}`}
    >
      {name}
    </button>
  )
}

/** 一次路径选择的参数。调用方持有当前项目版本，只有明确选择后才提交，空路径视为取消。 */
interface PathRequest {
  initialPath?: string
  allowFile?: boolean
  title?: string
  onClose: () => void
  onSelect: (path: string) => void
}

/** 接收 open（boolean）和选项（PathRequest），返回本轮选择器或空节点，无异常。
 * 路径浏览权限和可选的浏览界面分别判断。撤权时销毁输入与待处理回调，重新授权不能沿用旧确认。 */
export function FolderPickerModal({ open, ...request }: PathRequest & { open: boolean }) {
  const files = useCapability(CAP.fileBrowser)
  const available = useCapabilityAvailable('deploy.pick_path.v1')
  const { onClose } = request
  useEffect(() => {
    if (open && !files.available) onClose()
  }, [open, files.available, onClose])
  return open && files.available ? <PathChoice {...request} available={available} /> : null
}

/** 接收 request（PathRequest 与选择器是否可用的布尔标志），返回手动输入框或等待外部选择的空节点。
 * 模块缺席或调用失败时仍可输入路径。取消直接关闭，绝不自动提交初始目录，也不在提供者恢复后抢走输入。 */
function PathChoice(request: PathRequest & { available: boolean }) {
  const [manual, setManual] = useState(!request.available)
  const [path, setPath] = useState(request.initialPath === '~/' ? '' : request.initialPath ?? '')
  const cb = useRef(request)
  cb.current = request
  useEffect(() => {
    if (manual) return
    if (!request.available) {
      setManual(true)
      return
    }
    let alive = true
    const { initialPath, allowFile, title } = cb.current
    // 延迟到本轮挂载稳定后再调用，避免严格模式的首次清理留下重复弹窗。切换项目时忽略晚到结果。
    void Promise.resolve().then(async () => {
      if (!alive) return
      let result: { path: string | null }
      try {
        result = await call('deploy.pick_path.v1', { initial_path: initialPath, allow_file: allowFile, title })
      } catch {
        if (alive) setManual(true)
        return
      }
      if (!alive) return
      if (result.path) cb.current.onSelect(result.path)
      else cb.current.onClose()
    })
    return () => { alive = false }
  }, [manual, request.available])

  /** 接收 event（FormEvent，手动确认事件），无返回值。拒绝空输入，路径合法性和权限由宿主提交时复核。 */
  function select(event: FormEvent) {
    event.preventDefault()
    event.stopPropagation()
    if (path.trim()) request.onSelect(path.trim())
  }

  if (!manual) return null
  return <Dialog title={request.title || '选择本机目录'} onClose={request.onClose}
    description="目录浏览器暂不可用。请输入运行工作台的设备上的路径，路径仅在这台设备生效。">
    <form onSubmit={select} className="space-y-4">
      <Field label={request.allowFile ? '本机目录或单个文件' : '本机目录'}>
        <input className="ui-input w-full font-mono" aria-label="本机路径" autoFocus autoComplete="off"
          spellCheck={false} placeholder="~/projects/example" required value={path} onChange={event => setPath(event.target.value)} />
      </Field>
      <div className="flex justify-end gap-2">
        <button type="button" className="ui-btn" onClick={request.onClose}>取消</button>
        <button type="submit" className="ui-btn ui-btn-primary" disabled={!path.trim()}>使用此路径</button>
      </div>
    </form>
  </Dialog>
}

/** 无参数，异步返回新服务的项目 ID。取消、停用或拒绝时返回空值。 */
export function createService(): Promise<string | null> {
  return call('deploy.open_service_editor.v1', { mode: 'create' }).then(
    (r) => r.project_id,
    () => null,
  )
}

const SERVICE_TYPES: Record<string, string> = { binary: '二进制', frontend: '前端静态', script: 'Python / Node', docker: 'Docker', legacy: '存量纳管' }

/** 接收可选的服务类型字符串，返回标签，未知类型保留原值，无异常。 */
export function ServiceTypeBadge({ type }: { type?: string }) {
  return <Tag>{SERVICE_TYPES[type || ''] || type || '部署'}</Tag>
}
