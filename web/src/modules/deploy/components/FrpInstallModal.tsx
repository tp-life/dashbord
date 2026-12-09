import { useEffect, useState } from 'react'
import { AlertTriangle, ArrowLeft, Cable, CheckCircle2, Eye, Loader2, Minimize2, Play, Search, Square, X } from 'lucide-react'
import { api } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import { useShell } from '../../../shell/context'
import { openLink, type UiLink } from '../../../shell/live'
import type { CloudflareConfig, Host, InitTask } from '../../../types'
import { InitLogPane, useInitTaskStream } from './InitTaskStream'
import { isDarwin } from '../platform'

export type FrpInstallMode = 'frps' | 'frpc'

interface ServerOption {
  id: string
  host_id: string
  host_name: string
  addr: string
  bind_port: number
  subdomain_host: string
  vhost_http_port?: number
  dashboard_port?: number
  managed?: boolean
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
  vhost_http_port: string
  dashboard_port: string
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
  vhost_http_port: '8080',
  dashboard_port: '7500',
  token: '',
  subdomain_host: '',
  cloudflare_dns: true,
  dns_target: '',
  allow_ports: '6000-7000',
  version: 'latest',
  open_firewall: true,
  overwrite: false,
}

export interface FrpDetection {
  foreign: boolean
  managed: boolean
  running: boolean
  service: string
  config_path: string
  version: string
  summary: string
  settings?: {
    format: string
    bind_port: number
    auth_method: string
    has_token: boolean
    subdomain_host: string
    vhost_http_port: number
    allow_ports: string
    dashboard_addr: string
    dashboard_port: number
    warnings?: string[]
  }
  config_error?: string
  /** TCP ports in use on the host -> owning process. */
  listening?: Record<string, string>
  server_id?: string
  server_managed?: boolean
  error?: string
}

type Choice = 'adopt' | 'replace'
type PkgSource = 'auto' | 'remote' | 'local'

const PKG_SOURCE_HINT: Record<PkgSource, string> = {
  auto: '目标机器先尝试从 GitHub 下载；访问不了时由 Dashbord 下载后经 SSH 上传。',
  remote: '只在目标机器上从 GitHub 下载。',
  local: '由 Dashbord 所在机器下载官方安装包（校验 SHA-256，会缓存），再经 SSH 上传到目标机器。',
}

const taskName =(mode: FrpInstallMode) => (mode === 'frps' ? 'frps 安装' : 'frpc 安装')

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
  /** Where the user came from (组网 · frp): offered as a way back once done. */
  returnTo?: UiLink
  onTasksChange: () => void
  onClose: () => void
  onDone: () => void
}

/** Installs frps (Linux) or frpc (Linux / macOS) on a managed host as a background init task. */
export function FrpInstallModal({ target, tasks, cfConfig, returnTo, onTasksChange, onClose, onDone }: Props) {
  const { openPanelSettings } = useShell()
  const host = target?.host || null
  const mode = target?.mode || 'frps'
  const [srvForm, setSrvForm] = useState<ServerForm>(SERVER_DEFAULTS)
  const [cliForm, setCliForm] = useState<ClientForm>({ server_id: '', name: '', admin_port: '7400', version: 'latest', overwrite: false })
  const [cliServerMode, setCliServerMode] = useState<'existing' | 'external'>('existing')
  const [extSrv, setExtSrv] = useState({ addr: '', bind_port: '7000', token: '', subdomain_host: '' })
  const [servers, setServers] = useState<ServerOption[] | null>(null)
  const [existing, setExisting] = useState<{ server?: ServerOption; client?: ClientRecord }>({})
  const [preview, setPreview] = useState<{ config: string; script: string } | null>(null)
  const [previewTab, setPreviewTab] = useState<'config' | 'script'>('config')
  const [formErr, setFormErr] = useState('')
  const [activeTaskId, setActiveTaskId] = useState('')
  const [detect, setDetect] = useState<FrpDetection | null>(null)
  const [detecting, setDetecting] = useState(false)
  const [choice, setChoice] = useState<Choice>('adopt')
  const [inheritToken, setInheritToken] = useState(true)
  const [keepConfig, setKeepConfig] = useState(true)
  const [replaceCli, setReplaceCli] = useState(false)
  const [pkgSource, setPkgSource] = useState<PkgSource>('auto')
  const [adoptForm, setAdoptForm] = useState({ addr: '', enable_api: true })
  const [adopting, setAdopting] = useState(false)
  const [adoptResult, setAdoptResult] = useState<{ warnings: string[] } | null>(null)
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
    setAdoptResult(null)
    setReplaceCli(false)
    runDetect()
    api<{ servers: ServerOption[]; clients: ClientRecord[] }>('/api/frp/overview')
      .then((o) => {
        setServers(o.servers)
        setCliServerMode(o.servers.length > 0 ? 'existing' : 'external')
        setExtSrv({ addr: '', bind_port: '7000', token: '', subdomain_host: '' })
        const server = o.servers.find((s) => s.host_id === host.id)
        const client = o.clients.find((c) => c.host_id === host.id)
        setExisting({ server, client })
        if (server) {
          setSrvForm((f) => ({
            ...f,
            address: server.addr,
            bind_port: String(server.bind_port),
            subdomain_host: server.subdomain_host,
            ...(server.managed && server.vhost_http_port ? { vhost_http_port: String(server.vhost_http_port) } : {}),
            ...(server.managed && server.dashboard_port ? { dashboard_port: String(server.dashboard_port) } : {}),
          }))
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

  function runDetect() {
    if (!host) return
    setDetect(null)
    setDetecting(true)
    api<FrpDetection>('/api/frp/detect', { method: 'POST', body: JSON.stringify({ host_id: host.id, bin: mode }) })
      .then((d) => {
        setDetect(d)
        // An adopted record on this host: installing means converting it to Dashbord management.
        setChoice(d.server_id && !d.server_managed ? 'replace' : 'adopt')
        setInheritToken(Boolean(d.settings?.has_token))
        setAdoptForm({ addr: '', enable_api: true })
        // Default ports another program already uses: move them to the next free one.
        if (mode === 'frps' && d.listening) {
          setSrvForm((f) => {
            const taken = (p: number, others: number[]) => others.includes(p) || Boolean(portUser(d, p))
            const bind = Number(f.bind_port) || 7000
            let vhost = Number(f.vhost_http_port) || 8080
            while (taken(vhost, [bind]) && vhost < 65535) vhost++
            let api = Number(f.dashboard_port) || 7500
            while (taken(api, [bind, vhost]) && api < 65535) api++
            return { ...f, vhost_http_port: String(vhost), dashboard_port: String(api) }
          })
        }
        // Replacing keeps the ports clients already use: prefill them from the detected config.
        const st = d.settings
        if (mode === 'frps' && d.foreign && st) {
          setSrvForm((f) => ({
            ...f,
            bind_port: String(st.bind_port || 7000),
            allow_ports: st.allow_ports,
            // The old subDomainHost / vhostHTTPPort are kept as they are unless Caddy is enabled here.
          }))
        }
      })
      .catch((e) => setDetect({ error: e.message } as FrpDetection))
      .finally(() => setDetecting(false))
  }

  if (!host || !target) return null

  const foreign = Boolean(detect?.foreign)
  // An frps installed by Dashbord (possibly the Dashbord on another computer) can be taken over
  // as it is, instead of reinstalling it with a newly generated config.
  const importable = mode === 'frps' && !foreign && Boolean(detect?.managed)
  const replacing = foreign && (mode === 'frpc' ? replaceCli : choice === 'replace')
  // The install form is shown when nothing foreign exists or the user chose to replace it.
  const showForm = mode === 'frpc' || ((!foreign || choice === 'replace') && !(importable && choice === 'adopt'))

  const adopt = async () => {
    setAdopting(true)
    setFormErr('')
    try {
      const r = await api<{ warnings: string[] }>('/api/frp/servers/adopt', {
        method: 'POST',
        body: JSON.stringify({ host_id: host.id, addr: adoptForm.addr, enable_api: adoptForm.enable_api }),
      })
      setAdoptResult({ warnings: r.warnings || [] })
      onDone()
    } catch (e: any) {
      setFormErr(e.message)
    } finally {
      setAdopting(false)
    }
  }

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
    vhost_http_port: srvForm.subdomain_host.trim() ? Number(srvForm.vhost_http_port) || 8080 : 0,
    dashboard_port: Number(srvForm.dashboard_port) || 7500,
    replace: replacing,
    inherit_token: replacing && inheritToken && !srvForm.token.trim(),
    keep_config: replacing && keepConfig,
    overwrite: srvForm.overwrite || replacing,
    package_source: pkgSource,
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
    if (mode === 'frpc' && cliServerMode === 'existing' && !cliForm.server_id) {
      setFormErr('请先选择一个 frps 服务端')
      return
    }
    if (mode === 'frpc' && cliServerMode === 'external' && !extSrv.addr.trim()) {
      setFormErr('请填写外部服务端地址')
      return
    }
    if (mode === 'frpc' && foreign && !replaceCli) {
      setFormErr('这台机器上已有非 Dashbord 安装的 frpc，请先勾选「停止原有 frpc 并替换」')
      return
    }
    stream.begin()
    try {
      let targetServerId = cliForm.server_id
      if (mode === 'frpc' && cliServerMode === 'external') {
        const res = await api<{ server: ServerOption }>('/api/frp/servers/external', {
          method: 'POST',
          body: JSON.stringify({
            addr: extSrv.addr.trim(),
            bind_port: Number(extSrv.bind_port) || 7000,
            token: extSrv.token.trim(),
            subdomain_host: extSrv.subdomain_host.trim(),
          }),
        })
        targetServerId = res.server.id
        setServers((prev) => [...(prev || []), res.server])
        setCliForm((f) => ({ ...f, server_id: targetServerId }))
        setCliServerMode('existing')
      }
      const body =
        mode === 'frps'
          ? serverPayload()
          : { ...cliForm, server_id: targetServerId, admin_port: Number(cliForm.admin_port) || 7400, replace: replacing, package_source: pkgSource }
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

  // Ports the new frps needs that another program already listens on.
  const useSub = Boolean(srvForm.subdomain_host.trim())
  const portConflicts =
    mode !== 'frps' || !showForm
      ? {}
      : (Object.fromEntries(
          (
            [
              ['bind', Number(srvForm.bind_port) || 7000],
              ['api', Number(srvForm.dashboard_port) || 7500],
              ...(useSub ? [['vhost', Number(srvForm.vhost_http_port) || 8080]] : []),
            ] as [string, number][]
          )
            .map(([k, p]) => [k, portUser(detect, p)])
            .filter(([, u]) => u),
        ) as Record<string, string>)
  const webPortsBusy = useSub ? [80, 443].map((p) => [p, portUser(detect, p)] as const).filter(([, u]) => u && u !== 'caddy') : []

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
            {returnTo && (
              <button
                onClick={() => {
                  onClose()
                  openLink(returnTo)
                }}
                className="flex items-center gap-1 rounded-lg border border-hairline px-2.5 py-1 text-xs font-medium text-body hover:bg-surface-strong"
                title={running ? '安装在后台继续执行，不会中断' : undefined}
              >
                <ArrowLeft className="h-3.5 w-3.5" /> 返回组网 · frp
              </button>
            )}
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
          <fieldset disabled={running || adopting} className="space-y-3.5 text-xs lg:col-span-5">
            <DetectPanel
              mode={mode}
              detect={detect}
              detecting={detecting}
              onRetry={runDetect}
              choice={choice}
              setChoice={(c) => {
                setChoice(c)
                setPreview(null)
                setFormErr('')
              }}
              inheritToken={inheritToken}
              setInheritToken={setInheritToken}
              keepConfig={keepConfig}
              setKeepConfig={setKeepConfig}
              replaceCli={replaceCli}
              setReplaceCli={setReplaceCli}
            />
            {mode === 'frps' && (foreign || importable) && choice === 'adopt' ? (
              <div className="space-y-3">
                <div>
                  <label className="ui-label">客户端连接地址（可选）</label>
                  <input
                    className="ui-input font-mono"
                    value={adoptForm.addr}
                    onChange={(e) => setAdoptForm((f) => ({ ...f, addr: e.target.value }))}
                    placeholder={`留空 = ${host.host}`}
                  />
                </div>
                {foreign && detect?.settings && detect.settings.dashboard_port === 0 && (
                  <label className="flex items-start gap-2 text-body">
                    <input
                      type="checkbox"
                      className="mt-0.5"
                      checked={adoptForm.enable_api}
                      onChange={(e) => setAdoptForm((f) => ({ ...f, enable_api: e.target.checked }))}
                    />
                    <span>
                      开启仅本机可访问的管理 API（127.0.0.1），用于显示在线客户端与流量。会在原配置中加入 webServer 设置并重启 frps（先备份，失败自动还原）。
                    </span>
                  </label>
                )}
                {adoptResult && (
                  <div className="space-y-1 rounded-lg border border-hairline bg-tone-ok-soft p-3 text-[12px] text-tone-ok">
                    <div className="flex items-center gap-1.5 font-medium">
                      <CheckCircle2 className="h-3.5 w-3.5" /> {importable ? '已按机器上的现有配置纳入管理' : '已接管'}，可在「组网 · frp · 服务端」中查看
                    </div>
                    {adoptResult.warnings.map((w) => (
                      <div key={w} className="text-tone-warn">
                        · {w}
                      </div>
                    ))}
                  </div>
                )}
                {formErr && <div className="whitespace-pre-wrap text-tone-error">{formErr}</div>}
                <div className="flex justify-end gap-2 pt-1">
                  <button type="button" onClick={onClose} className="ui-btn">
                    {adoptResult ? '关闭' : '取消'}
                  </button>
                  {adoptResult && returnTo && (
                    <button
                      type="button"
                      className="ui-btn ui-btn-primary"
                      onClick={() => {
                        onClose()
                        openLink(returnTo)
                      }}
                    >
                      <ArrowLeft className="h-4 w-4" /> 返回组网 · frp
                    </button>
                  )}
                  {!adoptResult && (
                    <button type="button" onClick={adopt} className="ui-btn ui-btn-primary" disabled={(!importable && !detect?.settings) || adopting}>
                      {adopting ? <Loader2 className="h-4 w-4 animate-spin" /> : <CheckCircle2 className="h-4 w-4" />} {importable ? '沿用现有配置' : '接管'}
                    </button>
                  )}
                </div>
              </div>
            ) : !showForm ? null : mode === 'frps' ? (
              <>
                <div className="rounded-lg border border-hairline bg-tone-info-soft p-3 text-[12px] leading-relaxed text-tone-info">
                  安装 frp 服务端（systemd 服务 frps），用来把本机或其他机器的端口暴露到公网，访问者无需安装任何客户端。管理 API 只监听
                  127.0.0.1，由 Dashbord 经 SSH 读取。
                  {existing.server && !foreign && <div className="mt-1.5 text-body">该机器已安装过 frps；重装会沿用原 Token，已连接的客户端不受影响。</div>}
                </div>
                <div className="grid grid-cols-3 gap-3">
                  <div className="col-span-2">
                    <label className="ui-label">客户端连接地址（可选）</label>
                    <input className="ui-input font-mono" value={srvForm.address} onChange={(e) => setS('address', e.target.value)} placeholder="留空 = 机器公网 IP" />
                  </div>
                  <div>
                    <label className="ui-label">监听端口</label>
                    <input className="ui-input font-mono" value={srvForm.bind_port} onChange={(e) => setS('bind_port', e.target.value)} />
                    <PortBusy owner={portConflicts.bind} />
                  </div>
                </div>
                <div className="grid grid-cols-3 gap-3">
                  <div>
                    <label className="ui-label">管理 API 端口（仅 127.0.0.1）</label>
                    <input className="ui-input font-mono" value={srvForm.dashboard_port} onChange={(e) => setS('dashboard_port', e.target.value)} />
                    <PortBusy owner={portConflicts.api} />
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
                  {useSub && (
                    <div className="grid grid-cols-3 gap-3">
                      <div>
                        <label className="ui-label">vhost 端口（Caddy 反代到这里）</label>
                        <input className="ui-input font-mono" value={srvForm.vhost_http_port} onChange={(e) => setS('vhost_http_port', e.target.value)} />
                        <PortBusy owner={portConflicts.vhost} />
                      </div>
                      <div className="col-span-2 self-end pb-1.5 text-[12px] text-muted">frps 内部使用的 HTTP 端口，只需本机可达，不必对外开放；与已有程序冲突时换一个即可。</div>
                    </div>
                  )}
                  {webPortsBusy.length > 0 && (
                    <div className="text-[12px] text-tone-warn">
                      {webPortsBusy.map(([p, u]) => `${p} 端口已被 ${u} 占用`).join('，')}：Caddy 需要 80/443 来签发证书和提供 HTTPS。若这是你自己的 Nginx 等反代，请改用它转发到 vhost 端口，或不填子域名根域。
                    </div>
                  )}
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
                      <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-tone-warn">
                        <span>未配置 Cloudflare，请手动把 *.{srvForm.subdomain_host.trim()} 解析到这台机器。</span>
                        <button type="button" onClick={() => openPanelSettings('cloudflare')} className="shrink-0 font-medium text-primary hover:underline">
                          去配置 Cloudflare →
                        </button>
                      </div>
                    ))}
                </div>
                <div className="grid grid-cols-2 gap-3">
                  <div>
                    <label className="ui-label">frp 版本</label>
                    <input className="ui-input font-mono" value={srvForm.version} onChange={(e) => setS('version', e.target.value)} />
                  </div>
                  <PkgSourceField value={pkgSource} onChange={setPkgSource} />
                </div>
                <label className="flex items-center gap-2 text-body">
                  <input type="checkbox" checked={srvForm.open_firewall} onChange={(e) => setS('open_firewall', e.target.checked)} /> ufw 启用时自动放行所需端口
                </label>
                {!foreign && (
                  <label className="flex items-center gap-2 text-body">
                    <input type="checkbox" checked={srvForm.overwrite} onChange={(e) => setS('overwrite', e.target.checked)} /> 覆盖已有的非 Dashbord 配置（先自动备份）
                  </label>
                )}
              </>
            ) : (
              <>
                <div className="rounded-lg border border-hairline bg-tone-info-soft p-3 text-[12px] leading-relaxed text-tone-info">
                  在这台机器上安装 frp 客户端（{isDarwin(host) ? 'macOS LaunchDaemon com.dashbord.frpc，日志 /var/log/dashbord/frpc.log' : 'systemd 服务 frpc'}），连接到已安装的 frps。隧道在「组网 · frp · 隧道」中统一管理，保存后自动下发并热加载。
                  {existing.client && <div className="mt-1.5 text-body">该机器已有 frpc；重装会保留已有隧道。</div>}
                </div>
                <div className="space-y-2">
                  <div className="flex items-center justify-between">
                    <label className="ui-label mb-0">连接到服务端</label>
                    {servers && servers.length > 0 && (
                      <div className="inline-flex rounded-lg border border-hairline-soft bg-surface p-0.5 text-[11px]">
                        {(['existing', 'external'] as const).map((m) => (
                          <button
                            key={m}
                            type="button"
                            onClick={() => setCliServerMode(m)}
                            className={`rounded px-2 py-0.5 ${cliServerMode === m ? 'bg-surface-strong font-medium text-ink' : 'text-muted hover:text-ink'}`}
                          >
                            {m === 'existing' ? '已有服务端' : '填写外部服务端'}
                          </button>
                        ))}
                      </div>
                    )}
                  </div>
                  {cliServerMode === 'existing' && servers && servers.length > 0 ? (
                    <>
                      <select className="ui-input" value={cliForm.server_id} onChange={(e) => setC('server_id', e.target.value)}>
                        {servers.map((s) => (
                          <option key={s.id} value={s.id}>
                            {s.host_name || s.addr} · {s.addr}:{s.bind_port}
                          </option>
                        ))}
                      </select>
                      {selectedServer?.host_id === host.id && (
                        <div className="mt-1 text-[12px] text-muted">客户端与服务端在同一台机器上也可以，例如把仅监听本地的服务暴露出去。</div>
                      )}
                    </>
                  ) : (
                    <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
                      <div className="grid grid-cols-3 gap-2">
                        <div className="col-span-2">
                          <label className="ui-label">服务端地址（IP 或域名）</label>
                          <input
                            className="ui-input font-mono"
                            value={extSrv.addr}
                            onChange={(e) => setExtSrv((x) => ({ ...x, addr: e.target.value }))}
                            placeholder="frp.example.com 或 1.2.3.4"
                          />
                        </div>
                        <div>
                          <label className="ui-label">端口</label>
                          <input
                            className="ui-input font-mono"
                            value={extSrv.bind_port}
                            onChange={(e) => setExtSrv((x) => ({ ...x, bind_port: e.target.value }))}
                          />
                        </div>
                      </div>
                      <div className="grid grid-cols-2 gap-2">
                        <div>
                          <label className="ui-label">Token（可选）</label>
                          <input
                            className="ui-input font-mono"
                            type="password"
                            autoComplete="new-password"
                            value={extSrv.token}
                            onChange={(e) => setExtSrv((x) => ({ ...x, token: e.target.value }))}
                            placeholder="服务端 auth.token"
                          />
                        </div>
                        <div>
                          <label className="ui-label">HTTP 子域名根域（可选）</label>
                          <input
                            className="ui-input font-mono"
                            value={extSrv.subdomain_host}
                            onChange={(e) => setExtSrv((x) => ({ ...x, subdomain_host: e.target.value }))}
                            placeholder="如 frp.example.com"
                          />
                        </div>
                      </div>
                    </div>
                  )}
                </div>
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
                <div className="grid grid-cols-2 gap-3">
                  <PkgSourceField value={pkgSource} onChange={setPkgSource} />
                </div>
                {!foreign && (
                  <label className="flex items-center gap-2 text-body">
                    <input type="checkbox" checked={cliForm.overwrite} onChange={(e) => setC('overwrite', e.target.checked)} /> 覆盖已有的非 Dashbord 配置（先自动备份）
                  </label>
                )}
              </>
            )}
            {showForm && formErr && <div className="whitespace-pre-wrap text-tone-error">{formErr}</div>}
            {showForm && (
              <div className="flex justify-end gap-2 pt-1">
                {state === 'success' && returnTo && (
                  <button
                    type="button"
                    className="ui-btn ui-btn-primary"
                    onClick={() => {
                      onClose()
                      openLink(returnTo)
                    }}
                  >
                    <ArrowLeft className="h-4 w-4" /> 完成，返回组网 · frp
                  </button>
                )}
                {mode === 'frps' && (
                  <button type="button" onClick={loadPreview} className="ui-btn">
                    <Eye className="h-4 w-4" /> 预览配置
                  </button>
                )}
                <button
                  type="button"
                  onClick={start}
                  className="ui-btn ui-btn-primary"
                  disabled={
                    detecting ||
                    (mode === 'frpc' && (cliServerMode === 'existing' ? !servers?.length : !extSrv.addr.trim())) ||
                    Object.keys(portConflicts).length > 0
                  }
                  title={Object.keys(portConflicts).length > 0 ? '有端口已被其他程序占用，请先换一个' : undefined}
                >
                  {running ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                  {running ? '后台执行中...' : replacing ? `替换为 Dashbord 管理的 ${mode}` : mode === 'frps' ? '安装 frps' : '安装 frpc'}
                </button>
              </div>
            )}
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

interface DetectPanelProps {
  mode: FrpInstallMode
  detect: FrpDetection | null
  detecting: boolean
  onRetry: () => void
  choice: Choice
  setChoice: (c: Choice) => void
  inheritToken: boolean
  setInheritToken: (v: boolean) => void
  keepConfig: boolean
  setKeepConfig: (v: boolean) => void
  replaceCli: boolean
  setReplaceCli: (v: boolean) => void
}

/** Shows an frps / frpc already on the host and lets the user adopt or replace it. */
function DetectPanel(p: DetectPanelProps) {
  const { mode, detect, detecting } = p
  if (detecting) {
    return (
      <div className="flex items-center gap-2 rounded-lg border border-hairline-soft bg-surface p-3 text-muted">
        <Loader2 className="h-3.5 w-3.5 animate-spin" /> 正在检测机器上已有的 {mode}...
      </div>
    )
  }
  if (!detect) return null
  if (detect.error && !detect.foreign) {
    return (
      <div className="flex items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface p-3 text-[12px] text-tone-warn">
        <span>检测失败：{detect.error}（安装时还会再检测一次）</span>
        <button type="button" className="ui-btn" onClick={p.onRetry}>
          <Search className="h-3.5 w-3.5" /> 重试
        </button>
      </div>
    )
  }
  if (!detect.foreign && detect.managed && mode === 'frps') {
    return (
      <div className="space-y-1.5 rounded-lg border border-hairline-soft bg-surface p-3 text-[12px] leading-relaxed text-body">
        <div className="flex items-center gap-1.5 font-medium text-ink">
          <CheckCircle2 className="h-3.5 w-3.5 text-tone-ok" /> 这台机器上已有 Dashbord 安装的 frps
          {detect.version ? `（v${detect.version}）` : ''}
        </div>
        <label className="flex items-start gap-2">
          <input type="radio" className="mt-0.5" checked={p.choice === 'adopt'} onChange={() => p.setChoice('adopt')} />
          <span>
            <b>沿用现有配置</b>（推荐）：不重装、不重启，直接读取机器上的配置（端口、Token、子域名等）纳入管理。适合在另一台电脑上的 Dashbord
            里管理同一个 frps，已连接的客户端不受影响。
          </span>
        </label>
        <label className="flex items-start gap-2">
          <input type="radio" className="mt-0.5" checked={p.choice === 'replace'} onChange={() => p.setChoice('replace')} />
          <span>
            <b>重新安装</b>：按下方表单重新生成配置并重启 frps。
            {detect.server_id ? '' : '本机 Dashbord 没有它的记录，会生成新 Token，其他电脑上的 Dashbord 和已连接的客户端需要重新同步。'}
          </span>
        </label>
      </div>
    )
  }
  if (!detect.foreign) {
    return (
      <div className="flex items-center gap-2 rounded-lg border border-hairline-soft bg-surface p-2.5 text-[12px] text-muted">
        <CheckCircle2 className="h-3.5 w-3.5 text-tone-ok" />
        {detect.managed ? `已有 Dashbord 安装的 ${mode}，将原地更新` : `未发现已有的 ${mode}`}
      </div>
    )
  }
  const st = detect.settings
  const adoptedHere = Boolean(detect.server_id && !detect.server_managed)
  return (
    <div className="space-y-2.5 rounded-lg border border-hairline bg-tone-warn-soft p-3 text-[12px] leading-relaxed">
      <div className="flex items-start gap-2 font-medium text-tone-warn">
        <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
        <span>{detect.summary}</span>
      </div>
      {mode === 'frps' && (
        <div className="grid grid-cols-2 gap-x-3 gap-y-0.5 text-body">
          {st ? (
            <>
              <span>监听端口：{st.bind_port}</span>
              <span>
                认证：{st.auth_method}
                {st.auth_method === 'token' ? (st.has_token ? '（有 Token）' : '（无 Token）') : ''}
              </span>
              <span>端口范围：{st.allow_ports || '不限 / 多段'}</span>
              <span>子域名：{st.subdomain_host || '未设置'}</span>
              <span className="col-span-2">管理 API：{st.dashboard_port ? `${st.dashboard_addr}:${st.dashboard_port}` : '未开启'}</span>
              {st.warnings?.map((w) => (
                <span key={w} className="col-span-2 text-tone-warn">
                  · {w}
                </span>
              ))}
            </>
          ) : (
            <span className="col-span-2 text-tone-error">{detect.config_error || '无法读取配置'}</span>
          )}
        </div>
      )}
      {mode === 'frps' ? (
        <div className="space-y-1.5">
          {adoptedHere ? (
            <div className="text-body">
              这台机器的 frps 已被接管，接管后也可以直接在「服务端 · 配置」中修改它的配置，通常不需要替换。继续安装会停止它，改由 Dashbord 安装和管理（原服务文件与配置先备份）。
            </div>
          ) : (
            <>
              <label className="flex items-start gap-2 text-body">
                <input type="radio" className="mt-0.5" checked={p.choice === 'adopt'} onChange={() => p.setChoice('adopt')} />
                <span>
                  <b>接管</b>（推荐）：继续使用原有服务和配置文件，已连接的客户端不受影响；之后可在「服务端 · 配置」中用表单或直接编辑配置文件来修改，
                  改动写回原文件，表单未涉及的设置原样保留。
                </span>
              </label>
              <label className="flex items-start gap-2 text-body">
                <input type="radio" className="mt-0.5" checked={p.choice === 'replace'} onChange={() => p.setChoice('replace')} />
                <span>
                  <b>替换</b>：停止并禁用原有 frps（服务文件与配置先备份，容器只停止不删除），安装由 Dashbord 管理的 frps。监听端口、端口范围已按原配置预填，
                  默认沿用原配置中的其他设置（vhost 端口、子域名、自定义域名用的 HTTP/HTTPS 端口、插件等）。
                </span>
              </label>
            </>
          )}
          {p.choice === 'replace' && st?.has_token && (
            <label className="flex items-center gap-2 pl-5 text-body">
              <input type="checkbox" checked={p.inheritToken} onChange={(e) => p.setInheritToken(e.target.checked)} />
              沿用原 Token（已连接的客户端无需修改）
            </label>
          )}
          {p.choice === 'replace' && (
            <label className="flex items-start gap-2 pl-5 text-body">
              <input type="checkbox" className="mt-0.5" checked={p.keepConfig} onChange={(e) => p.setKeepConfig(e.target.checked)} />
              <span>
                沿用原配置中表单以外的设置（推荐，已有客户端的 HTTP/自定义域名隧道才能继续使用）。管理 API 会改为只监听 127.0.0.1，日志改为写入 systemd 日志；
                配置预览中不含这部分，安装日志会列出沿用的设置。
              </span>
            </label>
          )}
        </div>
      ) : (
        <label className="flex items-start gap-2 text-body">
          <input type="checkbox" className="mt-0.5" checked={p.replaceCli} onChange={(e) => p.setReplaceCli(e.target.checked)} />
          <span>停止原有 frpc 并替换为 Dashbord 安装的 frpc（原服务文件与配置先备份）。原 frpc 上的隧道需要在「隧道」页重新创建。</span>
        </label>
      )}
    </div>
  )
}

/** The program (other than frps, which is being replaced or updated) listening on a port. */
function portUser(d: FrpDetection | null, port: number): string {
  const owner = d?.listening?.[String(port)]
  if (owner === undefined || owner === 'frps') return ''
  return owner || '未知程序'
}

function PortBusy({ owner }: { owner?: string }) {
  if (!owner) return null
  return <div className="mt-1 text-[12px] text-tone-error">已被 {owner} 占用，请换一个</div>
}

function PkgSourceField({ value, onChange }: { value: PkgSource; onChange: (v: PkgSource) => void }) {
  return (
    <div>
      <label className="ui-label">安装包来源</label>
      <select className="ui-input" value={value} onChange={(e) => onChange(e.target.value as PkgSource)}>
        <option value="auto">自动（下载失败时改为上传）</option>
        <option value="local">本机下载后上传</option>
        <option value="remote">目标机器直接下载</option>
      </select>
      <div className="mt-1 text-[12px] text-muted">{PKG_SOURCE_HINT[value]}</div>
    </div>
  )
}
