/** 有限恢复授权只属于当前执行设备。预览刷新时丢弃旧勾选，防止用户确认了另一个版本。 */
import { remainingPermit, startReading } from '../operationEvidence'
import { usePendingConfirmation } from '../usePendingConfirmation'
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, formatTime, Notice, useLiveEvent, type Deployment } from '../runtime'
import type { RecoveryPermit } from '../hostTypes'
import { environmentLabel } from '../environments'

type Props = { dep: Deployment; close: () => void; refresh: () => void }
type Preview = {
  deployment_id: string
  project_id: string
  host_id: string
  updated_at: string
  route_key?: string
  active: boolean
  sampled_at: string
  deadline?: string
  permit_id?: string
  permit: RecoveryPermit
  reason?: string
  ticket?: string
  service?: string
  host?: string
  release?: string
}
const states: Record<string, string> = {
  watching: '等待定时巡检', suspect: '等待连续故障证据', maintenance: '维护中',
  unknown: '证据不足', starting: '正在尝试启动', cooldown: '等待冷却', manual: '需人工处理',
}

/** 接收 Props（实例快照、关闭与概览刷新函数），返回设备授权对话框。读取或提交失败保留人工操作入口，无自动重发。 */
export function RecoveryDialog({ dep, close, refresh }: Props) {
  const [preview, setPreview] = useState<Preview & { started: ReturnType<typeof startReading> }>()
  const [minutes, setMinutes] = useState(30)
  const [confirmed, setConfirmed] = usePendingConfirmation()
  const [revision, setRevision] = useState(0)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const sending = useRef(false)
  const url = '/api/deployments/' + encodeURIComponent(dep.id) + '/recovery'
  const permit = preview?.permit
  const active = preview?.active
  const eligible = !!preview?.ticket && preview.ticket === confirmed

  /** 接收实时通知，相关变更仅刷新本机状态，无返回值。提交期间由请求收尾统一刷新，防止乱序。 */
  useLiveEvent(event => {
    if (!sending.current && ['deploy.inspected', 'projects.changed', 'hosts.changed', 'features.changed', 'deploy.environments.changed', 'deploy.configuration.changed', 'reset'].includes(event.type)) {
      setConfirmed('')
      setRevision(n => n + 1)
    }
  })

  /** 依赖实例地址和刷新序号，无显式参数，返回取消函数。旧请求被取消时忽略结果，失败时禁用授权。 */
  useEffect(() => {
    const ctl = new AbortController()
    const started = startReading()
    let timer: number | undefined
    setConfirmed('')
    setPreview(undefined)
    api<Preview>(url, { signal: ctl.signal, cache: 'no-store' }).then(result => {
      if (ctl.signal.aborted) return
      // 设备可在没有许可时只返回拒绝原因。有授权能力的响应必须完整对应当前实例、连接路径和服务版本。
      if (!result.active && !result.ticket) {
        setPreview({ ...result, started })
        return
      }
      if ((result.active && !result.permit_id) || !dep.route_key || result.route_key !== dep.route_key || result.deployment_id !== dep.id ||
          result.project_id !== dep.project_id || result.host_id !== dep.host_id || result.updated_at !== dep.updated_at ||
          result.host !== dep.host_address || result.service !== dep.service_name || result.release !== dep.current_release) {
        throw new Error('设备许可目标已变化')
      }
      const deadline = result.active ? result.permit.expires : result.deadline
      const remaining = remainingPermit(result.sampled_at, deadline, started)
      /** 无参数和返回值。到期后的界面由用户主动刷新，已发出的操作由提交回调重新核对。 */
      const expire = () => {
        if (ctl.signal.aborted || sending.current) return
        setConfirmed('')
        setPreview({ ...result, started, active: false, ticket: undefined, reason: '许可或确认已到期，请刷新状态后重新核对。' })
      }
      if (!remaining) return expire()
      setPreview({ ...result, started })
      timer = window.setTimeout(expire, remaining)
    }).catch(() => {
      if (!ctl.signal.aborted) setError('无法核对设备许可，可直接撤销后重新查看。')
    })
    return () => {
      ctl.abort()
      window.clearTimeout(timer)
    }
  }, [dep, url, revision, setConfirmed])

  /** 接收 action（授权、维护或撤销），返回 Promise<void>。超时后只重读最新状态，防止请求重放。 */
  async function change(action: 'grant' | 'maintenance' | 'disable') {
    if (sending.current || (action === 'grant' && !eligible)) return
    // 后台标签页可能延迟执行过期定时器，提交时再次核对。撤销入口独立保留，避免读取失败时无法停止自动恢复。
    if (action !== 'disable' && (!preview || document.hidden || !navigator.onLine ||
        !remainingPermit(preview.sampled_at, action === 'grant' ? preview.deadline : preview.permit.expires, preview.started))) {
      setConfirmed('')
      setPreview(undefined)
      setError('无法确认许可仍有效，请刷新状态后重新核对。')
      return
    }
    sending.current = true
    setConfirmed('')
    setBusy(true)
    setError('')
    try {
      const body = action === 'grant'
        ? { action, project_id: dep.project_id, updated_at: dep.updated_at, minutes, desired: true, ticket: confirmed }
        : action === 'maintenance' ? { action, permit_id: preview?.permit_id } : { action }
      await api(url, { method: 'POST', body: JSON.stringify(body) })
      if (action === 'disable') close()
    } catch {
      setError('操作结果待核实，请核对最新状态、实例版本和巡检设置。')
    } finally {
      sending.current = false
      setBusy(false)
      setRevision(n => n + 1)
      refresh()
    }
  }

  return <Dialog open title="有限自动恢复" onClose={() => { if (!sending.current) close() }}
    description={[dep.project_name, environmentLabel(dep), dep.host_name, dep.instance_name || dep.service_name].filter(Boolean).join(' · ')}
    footer={<>
      <button type="button" className="ui-btn" disabled={busy} onClick={close}>关闭</button>
      <button type="button" className="ui-btn" disabled={busy}
        onClick={() => { setError(''); setConfirmed(''); setRevision(n => n + 1) }}>刷新状态</button>
      {(active || error || permit?.state === 'manual') && <button type="button" className="ui-btn" disabled={busy}
        onClick={() => void change('disable')}>撤销许可</button>}
      {active ? <button type="button" className="ui-btn" disabled={busy} onClick={() => void change('maintenance')}>维护 30 分钟</button>
        : <button type="button" className="ui-btn ui-btn-primary" disabled={!eligible || busy}
          onClick={() => void change('grant')}>授权当前执行设备</button>}
    </>}>
    <div className="space-y-3 text-sm">
      {error && <Notice tone="error">{error}</Notice>}
      {!preview && !error && <p role="status">正在核对当前设备…</p>}
      {preview?.reason && <p className="text-tone-warn">{preview.reason}</p>}
      {permit && <div className="space-y-1 rounded border border-hairline p-3">
        <p>{active || permit.state === 'manual' ? states[permit.state] || '待核对' : '未授权'} · 已尝试 {permit.attempts}/3 次 · 连续失败 {permit.failures} 次</p>
        {active && <p>许可到期 {formatTime(permit.expires)}</p>}
        {active && permit.state === 'maintenance' && <p>维护至 {formatTime(permit.pause_until)}，结束后重新取证。</p>}
        {active && permit.state === 'cooldown' && <p>最早重试 {formatTime(permit.retry_after)}</p>}
      </div>}
      <p>仅对开发或测试环境中已启用的远端 systemd 服务生效。连续两轮定时巡检确认故障并现场复核后才尝试启动，最多三次。离线、正常停止和探活失败本身都不会触发启动。</p>
      <p className="text-xs text-muted">发现停服或禁用自启、手动重启服务、切换巡检周期或面板进程退出会撤权。许可不随设备同步。维护和撤销无法收回已发出的命令。</p>
      {preview?.ticket && <fieldset disabled={busy} className="space-y-3">
        <p className="break-all">目标 {preview.host} · {preview.service} · {preview.release}</p>
        {preview.deadline && <p>请在 {formatTime(preview.deadline)} 前确认，提交后确认号即失效。</p>}
        <label className="flex items-center gap-2">授权时长
          <select className="ui-input" value={minutes} onChange={event => { setMinutes(Number(event.target.value)); setConfirmed('') }}>
            <option value={30}>30 分钟</option><option value={120}>2 小时</option><option value={480}>8 小时</option>
          </select>
        </label>
        <label className="flex items-center gap-2">
          <input type="checkbox" checked={eligible} onChange={event => setConfirmed(event.target.checked ? preview.ticket || '' : '')} />
          我期望此服务持续运行，并允许当前执行设备在所选时段内尝试启动
        </label>
      </fieldset>}
    </div>
  </Dialog>
}
