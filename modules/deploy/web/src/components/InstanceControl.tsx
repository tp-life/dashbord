/** 实例列表和部署概览共用一次性操作确认。预览与执行路径独立，刷新、断线和重新挂载都不能补发控制动作。 */
import { useEffect, useRef, useState } from 'react'
import { api, Dialog, Notice, useLiveEvent, type Deployment } from '../runtime'
import { risks, type Risk } from '../environments'

const actions = { start: '启动', stop: '停止', restart: '重启' } as const
const statuses = { running: '运行中', failed: '异常', stopped: '已停止', unknown: '待核实' } as const
type Action = keyof typeof actions
type Selection = { dep: Deployment; action: Action }
type Receipt = { id: string; action: Action; status: Deployment['runtime_status'] }
type Preview = Receipt & {
  confirmation: string; expires_at: string; host_id: string; host: string; address: string; account: string
  project_id: string; project: string; instance: string; service: string; mode: string
  environment: string; risk: Risk | ''; release: string; artifact: string
}
type Notify = (message: string, failed?: boolean) => void

/** 接收 refresh（列表刷新）与 notify（状态通知）回调，返回选中标识、打开入口与弹窗。重复触摸只允许保留首个目标，无异常。 */
export function useInstanceControl(refresh: () => void, notify: Notify) {
  const [selection, setSelection] = useState<Selection>()
  /** 接收 dep（列表快照）和 action（动作），无返回值。只打开预览，键盘快捷操作不能直接启动或停止服务。 */
  const open = (dep: Deployment, action: Action) => setSelection(current => current ?? { dep, action })
  return {
    id: selection?.dep.id, open,
    dialog: selection && <ControlDialog {...selection} close={() => setSelection(undefined)} refresh={refresh} notify={notify} />,
  }
}

/** 接收选中的实例与动作、关闭、刷新和通知回调，返回单目标确认弹窗。预览过期时须返回列表，提交失败只引导核实状态。 */
function ControlDialog({ dep, action, close, refresh, notify }: Selection & { close: () => void; refresh: () => void; notify: Notify }) {
  const url = '/api/deployments/' + encodeURIComponent(dep.id) + '/control/'
  const [preview, setPreview] = useState<Preview>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [checked, setChecked] = useState(false)
  const sending = useRef(false)
  const invalid = useRef(false)
  const label = actions[action]

  /** 接收 message（固定失效说明），无返回值。同步锁住待发送按钮，避免事件和点击处于同一轮时沿用过期确认。 */
  const discard = (message: string) => {
    if (sending.current) return
    invalid.current = true
    setPreview(undefined)
    setChecked(false)
    setError(message)
  }
  useLiveEvent(event => {
    if (['deploy.configuration.changed', 'deploy.environments.changed', 'hosts.changed', 'projects.changed', 'features.changed', 'reset'].includes(event.type)) {
      discard('实例或授权可能已变化，请返回列表重新核对。')
    }
  })
  useEffect(() => {
    const request = new AbortController()
    let timer: number | undefined
    // 仅提交操作名称和列表版本，配置、环境变量及自定义命令均不参与浏览器回传。
    api<Preview>(url + 'preview', {
      method: 'POST', body: JSON.stringify({ action, updated_at: dep.updated_at }),
      signal: request.signal, cache: 'no-store', timeoutMs: 12000,
    }).then(value => {
      if (request.signal.aborted || invalid.current) return
      const remaining = Date.parse(value.expires_at) - Date.now()
      if (value.id !== dep.id || value.host_id !== dep.host_id || value.project_id !== dep.project_id || value.action !== action ||
        value.mode !== dep.process_mode || !value.confirmation || !Number.isFinite(remaining) || remaining <= 0) {
        discard('未收到匹配的有效确认，请返回列表刷新。')
        return
      }
      setPreview(value)
      timer = window.setTimeout(() => discard('本次确认已过期，请重新选择实例。'), remaining)
    }).catch(() => {
      if (!request.signal.aborted && !invalid.current) discard('无法核对实例、主机或执行权限，请刷新列表并确认服务端支持操作预览。')
    })
    return () => { request.abort(); window.clearTimeout(timer) }
  }, [action, dep, url])

  /** 无参数，返回 Promise<void>。按钮同步占位，确认只提交一次。响应中断或身份不匹配时不再提交，保留巡检入口。 */
  async function confirm() {
    if (!preview || !checked || invalid.current || sending.current) return
    if (Date.now() >= Date.parse(preview.expires_at)) { discard('确认过期，请返回列表重新选择。'); return }
    sending.current = true
    setBusy(true)
    try {
      const receipt = await api<Receipt>(url + 'confirm', {
        method: 'POST', body: JSON.stringify({ action, confirmation: preview.confirmation }), cache: 'no-store', timeoutMs: 60000,
      })
      if (receipt.id !== dep.id || receipt.action !== action) throw new Error('回执与操作不匹配')
      const expected = action === 'stop' ? 'stopped' : 'running'
      const verified = receipt.status === expected
      notify(label + ' · ' + (preview.instance || preview.service || dep.id) + ' · ' +
        (verified ? statuses[expected] : '结果待核实，请重新巡检，勿重复操作'), !verified)
      close()
    } catch (reason) {
      invalid.current = true
      setPreview(undefined)
      setError((reason instanceof Error ? reason.message + '。' : '') + '请先重新巡检并核对目标，勿重复提交。')
    } finally {
      sending.current = false
      setBusy(false)
      refresh()
    }
  }
  const risk = preview?.risk
  const riskLabel = risk && Object.prototype.hasOwnProperty.call(risks, risk) ? risks[risk] + '风险' : '风险待核实'
  return <Dialog open title={'确认' + label + '实例'} description="影响 1 个部署实例 · 仅授权本次操作"
    onClose={() => { if (!sending.current) close() }}
    footer={<div className="flex flex-wrap gap-2">
      <button type="button" className="ui-btn min-h-11" disabled={busy} onClick={() => { close(); if (error) refresh() }}>{error ? '返回并刷新' : '取消'}</button>
      {preview && <button type="button" className="ui-btn ui-btn-primary min-h-11" disabled={busy || !checked} onClick={() => void confirm()}>
        {busy ? '正在核实…' : '确认' + label}
      </button>}
    </div>}>
    {error ? <Notice tone="error">{error}</Notice> : !preview ? <p role="status">正在核对目标与权限…</p> :
      <div className="space-y-3 break-all text-sm">
        <div className="rounded-lg border border-hairline bg-surface-sunken p-3">
          <p className="font-semibold text-ink">{preview.project || preview.project_id} · {preview.instance || preview.id}</p>
          <p className="font-medium text-tone-warn">{preview.environment || '未分配环境'} · {riskLabel}</p>
          <p>主机 · {preview.host || preview.host_id} · {preview.account || '默认账号'} @ {preview.address || preview.host_id}</p>
          <p>托管 · {preview.mode} · {preview.service || preview.id}</p>
          <p>当前版本 · {preview.release || '未登记'}</p>
          {preview.artifact && <p className="font-mono text-xs">SHA-256 {preview.artifact}</p>}
          <p>最近巡检 · {statuses[preview.status] || '待核实'}</p>
        </div>
        <p className="text-tone-warn">{action === 'start' ? '将尝试启动服务，请确认停机维护已经结束。' :
          '服务可能中断。本机对该服务的有限恢复授权将被撤销，失败也不会自动恢复授权。'}</p>
        {preview.mode === 'legacy' && <p>将执行实例配置的存量命令，可能影响其他资源。</p>}
        {preview.mode === 'docker' && <p>若使用 Compose，操作范围包含该实例的服务组。</p>}
        <p className="text-xs text-muted">仅核对了当前配置和本机权限。远端需管理权限以取得实例锁，执行时再次检查。有效至 {new Date(preview.expires_at).toLocaleTimeString()}。</p>
        <label className="flex min-h-11 items-center gap-2">
          <input type="checkbox" disabled={busy} checked={checked} onChange={event => setChecked(event.target.checked)} />
          我已核对环境、主机和{label}影响
        </label>
      </div>}
  </Dialog>
}
