import { useEffect, useState } from 'react'
import { Cable, Eye, Loader2, Minimize2, Play, Square, X } from 'lucide-react'
import { api } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import type { CloudflareConfig, Host, InitTask } from '../../../types'
import { InitLogPane, useInitTaskStream } from './InitTaskStream'

export type FrpInstallMode = 'frps' | 'frpc'

interface ServerOption {
  id: string
  host_id: string
  host_name: string
  addr: string
  bind_port: number
  subdomain_host: string
}

interface ClientRecord {
  host_id: string
  name: string
  admin_port: number
  server_id: string
}

interface ServerForm {
  address: string
  bind_port: string
  token: string
  subdomain_host: string
  cloudflare_dns: boolean
  dns_target: string
  allow_ports: string
  version: string
  open_firewall: boolean
  overwrite: boolean
}

interface ClientForm {
  server_id: string
  name: string
  admin_port: string
  version: string
  overwrite: boolean
}

const SERVER_DEFAULTS: ServerForm = {
  address: '',
  bind_port: '7000',
  token: '',
  subdomain_host: '',
  cloudflare_dns: true,
  dns_target: '',
  allow_ports: '6000-7000',
  version: 'latest',
  open_firewall: true,
  overwrite: false,
}

const taskName = (mode: FrpInstallMode) => (mode === 'frps' ? 'frps 安装' : 'frpc 安装')

export const frpClientName = (name: string) =>
  name
    .trim()
    .replace(/[^A-Za-z0-9_-]+/g, '-')
    .replace(/^[-_]+|[-_]+$/g, '')
    .slice(0, 63) || 'client'

interface Props {
  target: { mode: FrpInstallMode; host: Host } | null
  tasks: InitTask[]
  cfConfig: CloudflareConfig | null
  onTasksChange: () => void
  onClose: () => void
  onDone: () => void
}

/** Installs frps (server) or frpc (client) on a managed Linux host as a background init task. */
export function FrpInstallModal({ target, tasks, cfConfig, onTasksChange, onClose, onDone }: Props) {
  const host = target?.host || null
  const mode = target?.mode || 'frps'
  const [srvForm, setSrvForm] = useState<ServerForm>(SERVER_DEFAULTS)
  const [cliForm, setCliForm] = useState<ClientForm>({ server_id: '', name: '', admin_port: '7400', version: 'latest', overwrite: false })
  const [servers, setServers] = useState<ServerOption[] | null>(null)
  const [existing, setExisting] = useState<{ server?: ServerOption; client?: ClientRecord }>({})
  const [preview, setPreview] = useState<{ config: string; script: string } | null>(null)
  const [previewTab, setPreviewTab] = useState<'config' | 'script'>('config')
  const [formErr, setFormErr] = useState('')
  const [activeTaskId, setActiveTaskId] = useState('')
  const stream = useInitTaskStream(activeTaskId, { onDone, onTasksChange })
  const { logs, running, state } = stream

  useEscape(Boolean(target), onClose)

  useEffect(() => {
    if (!host) return
    setSrvForm(SERVER_DEFAULTS)
    setPreview(null)
    setFormErr('')
    setExisting({})
    const task = tasks.find((t) => t.host_id === host.id && t.status === 'running' && t.script_names?.includes(taskName(mode)))
    setActiveTaskId(task?.id || '')
    stream.reset(Boolean(task))
    setServers(null)
    api<{ servers: ServerOption[]; clients: ClientRecord[] }>('/api/frp/overview')
      .then((o) => {
        setServers(o.servers)
        const server = o.servers.find((s) => s.host_id === host.id)
        const client = o.clients.find((c) => c.host_id === host.id)
        setExisting({ server, client })
        if (server) {
          setSrvForm((f) => ({ ...f, address: server.addr, bind_port: String(server.bind_port), subdomain_host: server.subdomain_host }))
        }
        const others = o.servers.filter((s) => s.host_id !== host.id)
        setCliForm({
          server_id: client?.server_id || others[0]?.id || o.servers[0]?.id || '',
          name: client?.name || frpClientName(host.name),
          admin_port: String(client?.admin_port || 7400),
          version: 'latest',
          overwrite: false,
        })
      })
      .catch((e) => setFormErr(e.message))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [host?.id, mode])

  if (!host || !target) return null

  const setS = <K extends keyof ServerForm>(k: K, v: ServerForm[K]) => {
    setSrvForm((f) => ({ ...f, [k]: v }))
    setPreview(null)
    setFormErr('')
  }
  const setC = <K extends keyof ClientForm>(k: K, v: ClientForm[K]) => {
    setCliForm((f) => ({ ...f, [k]: v }))
    setFormErr('')
  }

  const serverPayload = () => ({
    ...srvForm,
    bind_port: Number(srvForm.bind_port) || 7000,
    cloudflare_dns: Boolean(cfConfig?.configured) && Boolean(srvForm.subdomain_host.trim()) && srvForm.cloudflare_dns,
  })

  const loadPreview = async () => {
    try {
      const p = await api<{ config: string; script: string }>(`/api/frps/preview?host_id=${encodeURIComponent(host.id)}`, {
        method: 'POST',
        body: JSON.stringify(serverPayload()),
      })
      setPreview(p)
      setPreviewTab('config')
    } catch (e: any) {
      setFormErr(e.message)
    }
  }

  const start = async () => {
    setFormErr('')
    if (mode === 'frpc' && !cliForm.server_id) {
      setFormErr('请先选择一个 frps 服务端')
      return
    }
    stream.begin()
    try {
      const body =
        mode === 'frps' ? serverPayload() : { ...cliForm, admin_port: Number(cliForm.admin_port) || 7400 }
      const created = await api<InitTask>(`/api/hosts/${host.id}/${mode}`, { method: 'POST', body: JSON.stringify(body) })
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

  const selectedServer = servers?.find((s) => s.id === cliForm.server_id)

  return (
    <div className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="flex max-h-[90vh] w-full max-w-5xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
        <div className="flex items-center justify-between border-b border-hairline-soft px-5 py-3.5">
          <div className="flex items-center gap-2.5">
            <Cable className="h-4 w-4 text-tone-info" />
            <span className="font-semibold text-ink">
              {mode === 'frps' ? '安装 frps 服务端' : '安装 frpc 客户端'} · {host.name} ({host.host})
            </span>
          </div>
          <div className="flex items-center gap-2">
            {running && (
              <button
                onClick={onClose}
                className="flex items-center gap-1 rounded-lg border border-hairline bg-tone-info-soft px-2.5 py-1 text-xs font-medium text-tone-info"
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
            {mode === 'frps' ? (
              <>
                <div className="rounded-lg border border-hairline bg-tone-info-soft p-3 text-[12px] leading-relaxed text-tone-info">
                  安装 frp 服务端（systemd 服务 frps），用来把本机或其他机器的端口暴露到公网，访问者无需安装任何客户端。管理 API 只监听
                  127.0.0.1，由 Dashbord 经 SSH 读取。
                  {existing.server && <div className="mt-1.5 text-body">该机器已安装过 frps；重装会沿用原 Token，已连接的客户端不受影响。</div>}
                </div>
                <div className="grid grid-cols-3 gap-3">
                  <div className="col-span-2">
                    <label className="ui-label">客户端连接地址（可选）</label>
                    <input className="ui-input font-mono" value={srvForm.address} onChange={(e) => setS('address', e.target.value)} placeholder="留空 = 机器公网 IP" />
                  </div>
                  <div>
                    <label className="ui-label">监听端口</label>
                    <input className="ui-input font-mono" value={srvForm.bind_port} onChange={(e) => setS('bind_port', e.target.value)} />
                  </div>
                </div>
                <div>
                  <label className="ui-label">Token（可选）</label>
                  <input
                    className="ui-input font-mono"
                    type="password"
                    autoComplete="off"
                    value={srvForm.token}
                    onChange={(e) => setS('token', e.target.value)}
                    placeholder={existing.server ? '留空沿用原 Token' : '留空自动生成'}
                  />
                </div>
                <div>
                  <label className="ui-label">TCP/UDP 可用端口范围</label>
                  <input className="ui-input font-mono" value={srvForm.allow_ports} onChange={(e) => setS('allow_ports', e.target.value)} placeholder="留空 = 不限制" />
                </div>
                <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
                  <label className="ui-label">HTTP 子域名根域（可选）</label>
                  <input
                    className="ui-input font-mono"
                    value={srvForm.subdomain_host}
                    onChange={(e) => setS('subdomain_host', e.target.value)}
                    placeholder="frp.example.com"
                  />
                  <div className="text-[12px] text-muted">
                    填写后可创建 HTTP 隧道，以 https://&lt;名字&gt;.{srvForm.subdomain_host.trim() || 'frp.example.com'} 访问；由 Caddy 签发证书（未安装会先装 Caddy，需 80/443 可用）。
                  </div>
                  {srvForm.subdomain_host.trim() &&
                    (cfConfig?.configured ? (
                      <>
                        <label className="flex items-center gap-2 text-body">
                          <input type="checkbox" checked={srvForm.cloudflare_dns} onChange={(e) => setS('cloudflare_dns', e.target.checked)} />
                          自动写入 Cloudflare 泛解析 *.{srvForm.subdomain_host.trim()}（仅 DNS）
                        </label>
                        {srvForm.cloudflare_dns && (
                          <input
                            className="ui-input font-mono"
                            value={srvForm.dns_target}
                            onChange={(e) => setS('dns_target', e.target.value)}
                            placeholder="解析目标 IP（留空自动获取）"
                          />
                        )}
                      </>
                    ) : (
                      <div className="text-[12px] text-tone-warn">未配置 Cloudflare，请手动把 *.{srvForm.subdomain_host.trim()} 解析到这台机器。</div>
                    ))}
                </div>
                <div className="grid grid-cols-2 gap-3">
                  <div>
                    <label className="ui-label">frp 版本</label>
                    <input className="ui-input font-mono" value={srvForm.version} onChange={(e) => setS('version', e.target.value)} />
                  </div>
                </div>
                <label className="flex items-center gap-2 text-body">
                  <input type="checkbox" checked={srvForm.open_firewall} onChange={(e) => setS('open_firewall', e.target.checked)} /> ufw 启用时自动放行所需端口
                </label>
                <label className="flex items-center gap-2 text-body">
                  <input type="checkbox" checked={srvForm.overwrite} onChange={(e) => setS('overwrite', e.target.checked)} /> 覆盖已有的非 Dashbord 配置（先自动备份）
                </label>
              </>
            ) : (
              <>
                <div className="rounded-lg border border-hairline bg-tone-info-soft p-3 text-[12px] leading-relaxed text-tone-info">
                  在这台机器上安装 frp 客户端（systemd 服务 frpc），连接到已安装的 frps。隧道在「组网 · frp · 隧道」中统一管理，保存后自动下发并热加载。
                  {existing.client && <div className="mt-1.5 text-body">该机器已有 frpc；重装会保留已有隧道。</div>}
                </div>
                {servers && servers.length === 0 ? (
                  <div className="rounded-lg border border-hairline-soft bg-surface p-3 text-[12px] text-tone-warn">
                    还没有 frps 服务端：请先在一台有公网 IP 的机器上执行「安装 frps」。
                  </div>
                ) : (
                  <div>
                    <label className="ui-label">连接到服务端</label>
                    <select className="ui-input" value={cliForm.server_id} onChange={(e) => setC('server_id', e.target.value)}>
                      {(servers || []).map((s) => (
                        <option key={s.id} value={s.id}>
                          {s.host_name || s.addr} · {s.addr}:{s.bind_port}
                        </option>
                      ))}
                    </select>
                    {selectedServer?.host_id === host.id && (
                      <div className="mt-1 text-[12px] text-muted">客户端与服务端在同一台机器上也可以，例如把仅监听本地的服务暴露出去。</div>
                    )}
                  </div>
                )}
                <div className="grid grid-cols-2 gap-3">
                  <div>
                    <label className="ui-label">客户端标识</label>
                    <input className="ui-input font-mono" value={cliForm.name} onChange={(e) => setC('name', e.target.value)} />
                    <div className="mt-1 text-[12px] text-muted">服务端上的隧道名会带上这个前缀</div>
                  </div>
                  <div>
                    <label className="ui-label">本地管理端口</label>
                    <input className="ui-input font-mono" value={cliForm.admin_port} onChange={(e) => setC('admin_port', e.target.value)} />
                  </div>
                  <div>
                    <label className="ui-label">frp 版本</label>
                    <input className="ui-input font-mono" value={cliForm.version} onChange={(e) => setC('version', e.target.value)} />
                  </div>
                </div>
                <label className="flex items-center gap-2 text-body">
                  <input type="checkbox" checked={cliForm.overwrite} onChange={(e) => setC('overwrite', e.target.checked)} /> 覆盖已有的非 Dashbord 配置（先自动备份）
                </label>
              </>
            )}
            {formErr && <div className="whitespace-pre-wrap text-tone-error">{formErr}</div>}
            <div className="flex justify-end gap-2 pt-1">
              {mode === 'frps' && (
                <button type="button" onClick={loadPreview} className="ui-btn">
                  <Eye className="h-4 w-4" /> 预览配置
                </button>
              )}
              <button type="button" onClick={start} className="ui-btn ui-btn-primary" disabled={mode === 'frpc' && !servers?.length}>
                {running ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                {running ? '后台执行中...' : mode === 'frps' ? '安装 frps' : '安装 frpc'}
              </button>
            </div>
          </fieldset>

          <div className="flex min-h-[320px] flex-col gap-2 lg:col-span-7">
            {preview && !running && logs.length === 0 ? (
              <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border border-hairline">
                <div className="flex gap-1 border-b border-hairline-soft bg-surface px-2 py-1.5 text-xs">
                  {(['config', 'script'] as const).map((t) => (
                    <button
                      key={t}
                      onClick={() => setPreviewTab(t)}
                      className={`rounded px-2 py-0.5 ${previewTab === t ? 'bg-surface-strong text-ink' : 'text-muted hover:text-ink'}`}
                    >
                      {t === 'config' ? 'frps.toml' : '安装脚本'}
                    </button>
                  ))}
                </div>
                <pre className="min-h-0 flex-1 overflow-auto p-3 font-mono text-[12px] leading-relaxed text-body">{preview[previewTab]}</pre>
              </div>
            ) : (
              <div className="flex min-h-0 flex-1 flex-col">
                <InitLogPane
                  logs={logs}
                  running={running}
                  state={state}
                  successText={mode === 'frps' ? 'frps 已安装' : 'frpc 已安装'}
                  empty="在后台执行，关闭弹窗不会中断"
                  highlight={(m) => (m.includes('安装完成') || m.includes('已就绪') ? 'text-tone-ok' : m.startsWith('[DNS]') ? 'text-tone-warn' : '')}
                />
              </div>
            )}
            {running && (
              <button
                onClick={cancel}
                className="flex items-center justify-center gap-1 self-end rounded-lg border border-hairline bg-tone-error-soft px-3 py-1.5 text-xs text-tone-error"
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
