import { useEffect, useState } from 'react'
import { Loader2, Minimize2, Network, Play, Square, X } from 'lucide-react'
import { api } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import { useShell } from '../../../shell/context'
import type { Host, InitTask } from '../../../types'
import { InitLogPane, useInitTaskStream } from './InitTaskStream'

interface JoinInfo {
  login_server: string
  headscale_host: string
  headscale_user: string
}

interface Form {
  login_server: string
  generate_key: boolean
  auth_key: string
  user: string
  hostname: string
  accept_routes: boolean
  switch_address: boolean
}

interface Props {
  host: Host | null
  tasks: InitTask[]
  onTasksChange: () => void
  onClose: () => void
  onDone: () => void
}

/** Installs Tailscale on a managed host and joins it to the tailnet with a pre-auth key. */
export function TailnetJoinModal({ host, tasks, onTasksChange, onClose, onDone }: Props) {
  const { connectors, openConnectors } = useShell()
  const tsOn = connectors.some((c) => c.id === 'tailscale' && c.enabled)
  const [info, setInfo] = useState<JoinInfo | null>(null)
  const [loadingInfo, setLoadingInfo] = useState(false)
  const [form, setForm] = useState<Form | null>(null)
  const [formErr, setFormErr] = useState('')
  const [activeTaskId, setActiveTaskId] = useState('')
  const stream = useInitTaskStream(activeTaskId, { onDone, onTasksChange })
  const { logs, running, state } = stream

  useEscape(Boolean(host), onClose)

  useEffect(() => {
    if (!host) return
    const base: Form = {
      login_server: '',
      generate_key: false,
      auth_key: '',
      user: '',
      hostname: host.name.toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 63),
      accept_routes: false,
      switch_address: true,
    }
    setForm(base)
    setFormErr('')
    setInfo(null)
    const existing = tasks.find((t) => t.host_id === host.id && t.status === 'running' && t.script_names?.includes('加入 tailnet'))
    setActiveTaskId(existing?.id || '')
    stream.reset(Boolean(existing))
    if (!tsOn) return
    setLoadingInfo(true)
    api<JoinInfo>('/api/x/tailscale/join-info')
      .then((i) => {
        setInfo(i)
        setForm((f) => f && { ...f, login_server: i.login_server, generate_key: Boolean(i.login_server && i.headscale_host), user: i.headscale_user })
      })
      .catch(() => setInfo(null))
      .finally(() => setLoadingInfo(false))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [host?.id])

  if (!host || !form) return null

  const set = <K extends keyof Form>(k: K, v: Form[K]) => {
    setForm((f) => f && { ...f, [k]: v })
    setFormErr('')
  }
  const canGenerate = Boolean(info?.headscale_host && form.login_server)
  const joined = (host.tailscale_ips || []).length > 0

  const start = async () => {
    setFormErr('')
    stream.begin()
    try {
      const body = { ...form, generate_key: canGenerate && form.generate_key, auth_key: canGenerate && form.generate_key ? '' : form.auth_key }
      const created = await api<InitTask>(`/api/hosts/${host.id}/tailnet-join`, { method: 'POST', body: JSON.stringify(body) })
      onTasksChange()
      setActiveTaskId(created.id)
    } catch (e: any) {
      stream.fail(e.message)
    }
  }

  const cancel = async () => {
    if (!activeTaskId) return
    await api(`/api/init-tasks/${activeTaskId}/cancel`, { method: 'POST' }).catch(() => {})
    onTasksChange()
  }

  return (
    <div className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="flex max-h-[90vh] w-full max-w-5xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
        <div className="flex items-center justify-between border-b border-hairline-soft px-5 py-3.5">
          <div className="flex items-center gap-2.5">
            <Network className="h-4 w-4 text-tone-info" />
            <span className="font-semibold text-ink">
              加入 Tailscale 网络 · {host.name} ({host.host})
            </span>
          </div>
          <div className="flex items-center gap-2">
            {running && (
              <button
                onClick={onClose}
                className="flex items-center gap-1 rounded-lg border border-hairline bg-tone-info-soft px-2.5 py-1 text-xs font-medium text-tone-info hover:bg-primary-hover/25"
                title="关闭弹窗并在后台继续执行，不会中断"
              >
                <Minimize2 className="h-3.5 w-3.5" /> 转到后台继续执行
              </button>
            )}
            <button onClick={onClose} className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        <div className="grid min-h-0 flex-1 gap-5 overflow-y-auto p-5 lg:grid-cols-12">
          <fieldset disabled={running} className="space-y-3.5 text-xs lg:col-span-5">
            <div className="rounded-lg border border-hairline bg-tone-info-soft p-3 text-[12px] leading-relaxed text-tone-info">
              在目标机器上安装 Tailscale（未安装时使用官方脚本），用预授权密钥登录，无需浏览器登录或手动批准。加入后这台机器会出现在 Tailscale 节点列表中，并自动与这台机器关联。
              {joined && <div className="mt-1.5 text-body">该机器已有 Tailscale 地址 {host.tailscale_ips!.join(', ')}；若已在线将跳过登录。</div>}
            </div>
            {!tsOn && (
              <div className="rounded-lg border border-hairline-soft bg-surface p-3 text-[12px] text-muted">
                Tailscale 集成未启用，需手动填写控制服务器和密钥；
                <button type="button" className="text-tone-info hover:underline" onClick={() => openConnectors('tailscale')}>
                  去外部工具中启用
                </button>
                后可自动带出当前 tailnet 并在 Headscale 上生成密钥。
              </div>
            )}
            <div>
              <label className="ui-label">控制服务器</label>
              <input
                className="ui-input font-mono"
                value={form.login_server}
                onChange={(e) => set('login_server', e.target.value)}
                placeholder="https://headscale.example.com（留空 = Tailscale 官方）"
              />
              {loadingInfo && (
                <div className="mt-1 flex items-center gap-1 text-[12px] text-muted">
                  <Loader2 className="h-3 w-3 animate-spin" /> 读取当前 tailnet...
                </div>
              )}
            </div>
            <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
              <label className={`flex items-center gap-2 ${canGenerate ? 'text-body' : 'text-muted'}`}>
                <input type="radio" disabled={!canGenerate} checked={canGenerate && form.generate_key} onChange={() => set('generate_key', true)} />
                在 Headscale 上自动生成一次性密钥
              </label>
              {canGenerate && form.generate_key && (
                <div className="ml-5">
                  <label className="ui-label">Headscale 用户</label>
                  <input className="ui-input font-mono" value={form.user} onChange={(e) => set('user', e.target.value)} placeholder="节点归属的用户" />
                </div>
              )}
              {!canGenerate && (
                <div className="ml-5 text-[12px] text-muted">
                  {form.login_server ? '尚未记录 Headscale 所在的机器（在 Tailscale · 登录页批准一次设备后即可）' : '使用 Tailscale 官方控制服务器时需在管理后台生成 auth key'}
                </div>
              )}
              <label className="flex items-center gap-2 text-body">
                <input type="radio" checked={!(canGenerate && form.generate_key)} onChange={() => set('generate_key', false)} />
                手动填写预授权密钥
              </label>
              {!(canGenerate && form.generate_key) && (
                <input
                  className="ui-input ml-5 w-[calc(100%-1.25rem)] font-mono"
                  type="password"
                  autoComplete="off"
                  value={form.auth_key}
                  onChange={(e) => set('auth_key', e.target.value)}
                  placeholder="tskey-auth-… / headscale preauthkeys create 的输出"
                />
              )}
            </div>
            <div>
              <label className="ui-label">节点名（可选）</label>
              <input className="ui-input font-mono" value={form.hostname} onChange={(e) => set('hostname', e.target.value)} placeholder="留空使用机器主机名" />
            </div>
            <label className="flex items-center gap-2 text-body">
              <input type="checkbox" checked={form.accept_routes} onChange={(e) => set('accept_routes', e.target.checked)} /> 接受其他节点通告的子网路由
            </label>
            <label className="flex items-start gap-2 text-body">
              <input type="checkbox" className="mt-0.5" checked={form.switch_address} onChange={(e) => set('switch_address', e.target.checked)} />
              <span>
                加入后改用 Tailscale 地址 SSH 连接
                <span className="block text-[12px] text-muted">先验证能经 Tailscale 地址连上再切换，连不上则保留原地址；切换后可关闭公网 22 端口</span>
              </span>
            </label>
            {formErr && <div className="text-tone-error">{formErr}</div>}
            <div className="flex justify-end pt-1">
              <button type="button" onClick={start} className="ui-btn ui-btn-primary">
                {running ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                {running ? '后台执行中...' : '加入 tailnet'}
              </button>
            </div>
          </fieldset>

          <div className="flex min-h-[320px] flex-col gap-2 lg:col-span-7">
            <div className="flex min-h-0 flex-1 flex-col">
              <InitLogPane
                logs={logs}
                running={running}
                state={state}
                successText="已加入 tailnet"
                empty="点击「加入 tailnet」；在后台执行，关闭弹窗不会中断"
                highlight={(m) => (m.startsWith('Tailscale 地址') || m.includes('SSH 地址已') ? 'text-tone-ok' : m.includes('保留原地址') ? 'text-tone-warn' : '')}
              />
            </div>
            {running && (
              <button
                onClick={cancel}
                className="flex items-center justify-center gap-1 self-end rounded-lg border border-hairline bg-tone-error-soft px-3 py-1.5 text-xs text-tone-error hover:opacity-90/25 lg:flex"
              >
                <Square className="h-3.5 w-3.5" /> 中止
              </button>
            )}
          </div>
        </div>
      </div>
    </div>
  )
}
