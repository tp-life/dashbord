import { useEffect, useState } from 'react'
import { Eye, FileCode2, ListChecks, Loader2, Save, X } from 'lucide-react'
import { api } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import { useShell } from '../../../shell/context'
import { Notice, Segmented } from '../../../ui/kit'
import { ServerName, type FrpServer } from './FrpPages'
import { ModalShell } from '../../../ui/modal'

interface Options {
  bind_port: number
  token: string
  subdomain_host: string
  vhost_http_port: number
  allow_ports: string
  dashboard_port: number
  dashboard_user: string
  dashboard_pass: string
  open_firewall: boolean
  max_ports_per_client: number
  tls_force: boolean
  tcp_mux: boolean | null
  kcp_bind_port: number
  quic_bind_port: number
  log_level: string
  log_max_days: number
  custom: string
}

interface Form {
  bind_port: string
  token: string
  allow_ports: string
  max_ports_per_client: string
  subdomain_host: string
  vhost_http_port: string
  cloudflare_dns: boolean
  dns_target: string
  dashboard_port: string
  dashboard_user: string
  dashboard_pass: string
  tls_force: boolean
  tcp_mux: 'default' | 'on' | 'off'
  kcp_bind_port: string
  quic_bind_port: string
  log_level: string
  log_max_days: string
  custom: string
  open_firewall: boolean
}

interface SettingsResponse {
  options?: Options
  managed: boolean
  dns_available?: boolean
  // Adopted servers.
  editable?: boolean
  text_editable?: boolean
  reason?: string
  config_path?: string
  format?: string
  has_token?: boolean
}

const toForm = (o: Options, adopted: boolean): Form => ({
  bind_port: String(o.bind_port || 7000),
  token: '',
  allow_ports: o.allow_ports || '',
  max_ports_per_client: o.max_ports_per_client ? String(o.max_ports_per_client) : '',
  subdomain_host: o.subdomain_host || '',
  vhost_http_port: o.vhost_http_port ? String(o.vhost_http_port) : adopted ? '' : '8080',
  cloudflare_dns: false,
  dns_target: '',
  dashboard_port: o.dashboard_port ? String(o.dashboard_port) : adopted ? '' : '7500',
  dashboard_user: o.dashboard_user || 'admin',
  dashboard_pass: '',
  tls_force: Boolean(o.tls_force),
  tcp_mux: o.tcp_mux == null ? 'default' : o.tcp_mux ? 'on' : 'off',
  kcp_bind_port: o.kcp_bind_port ? String(o.kcp_bind_port) : '',
  quic_bind_port: o.quic_bind_port ? String(o.quic_bind_port) : '',
  log_level: o.log_level || (adopted ? '' : 'info'),
  log_max_days: o.log_max_days ? String(o.log_max_days) : '',
  custom: o.custom || '',
  open_firewall: Boolean(o.open_firewall),
})

const num = (s: string) => Number(s.trim()) || 0

const toPayload = (f: Form) => ({
  bind_port: num(f.bind_port),
  token: f.token.trim(),
  allow_ports: f.allow_ports.trim(),
  max_ports_per_client: num(f.max_ports_per_client),
  subdomain_host: f.subdomain_host.trim(),
  vhost_http_port: num(f.vhost_http_port),
  cloudflare_dns: f.cloudflare_dns && Boolean(f.subdomain_host.trim()),
  dns_target: f.dns_target.trim(),
  dashboard_port: num(f.dashboard_port),
  dashboard_user: f.dashboard_user.trim(),
  dashboard_pass: f.dashboard_pass,
  tls_force: f.tls_force,
  tcp_mux: f.tcp_mux === 'default' ? null : f.tcp_mux === 'on',
  kcp_bind_port: num(f.kcp_bind_port),
  quic_bind_port: num(f.quic_bind_port),
  log_level: f.log_level,
  log_max_days: num(f.log_max_days),
  custom: f.custom,
  open_firewall: f.open_firewall,
})

function Section({ title, hint, children }: { title: string; hint?: string; children: React.ReactNode }) {
  return (
    <section className="space-y-2.5 rounded-lg border border-hairline-soft bg-surface p-3.5">
      <div>
        <div className="text-[13px] font-semibold text-ink">{title}</div>
        {hint && <div className="mt-0.5 text-[12px] text-muted">{hint}</div>}
      </div>
      {children}
    </section>
  )
}

function Field({ label, children, hint, span }: { label: string; children: React.ReactNode; hint?: string; span?: boolean }) {
  return (
    <div className={span ? 'col-span-2' : ''}>
      <label className="ui-label">{label}</label>
      {children}
      {hint && <div className="mt-1 text-[12px] text-muted">{hint}</div>}
    </div>
  )
}

/**
 * The frps settings form. Dashbord-managed servers get a freshly rendered frps.toml; adopted servers
 * have their own config file patched in place (keys the form does not cover stay as they are), or
 * edited as text. Either way frps is restarted with rollback.
 */
export function ServerSettingsModal({ server, onClose, onSaved }: { server: FrpServer; onClose: () => void; onSaved: () => void }) {
  const { notify } = useShell()
  const [form, setForm] = useState<Form | null>(null)
  const [meta, setMeta] = useState<SettingsResponse | null>(null)
  const [mode, setMode] = useState<'form' | 'text'>('form')
  const [dnsAvailable, setDnsAvailable] = useState(false)
  const [loadErr, setLoadErr] = useState('')
  const [preview, setPreview] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState<'' | 'preview' | 'save'>('')
  const [log, setLog] = useState<string[]>([])
  const [warnings, setWarnings] = useState<string[]>([])
  const [done, setDone] = useState(false)
  useEscape(busy !== 'save', onClose)

  useEffect(() => {
    api<SettingsResponse>(`/api/frp/servers/${server.id}/settings`)
      .then((r) => {
        setMeta(r)
        if (r.options) setForm(toForm(r.options, !r.managed))
        setDnsAvailable(Boolean(r.dns_available))
        if (!r.managed && !r.editable) setMode('text')
      })
      .catch((e) => setLoadErr(e.message))
  }, [server.id])

  const set = <K extends keyof Form>(k: K, v: Form[K]) => {
    setForm((f) => (f ? { ...f, [k]: v } : f))
    setPreview('')
    setErr('')
    setDone(false)
  }

  const doPreview = async () => {
    if (!form) return
    setBusy('preview')
    setErr('')
    try {
      const r = await api<{ config: string }>(`/api/frp/servers/${server.id}/settings/preview`, { method: 'POST', body: JSON.stringify(toPayload(form)) })
      setPreview(r.config)
      setLog([])
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy('')
    }
  }

  const save = async () => {
    if (!form) return
    setBusy('save')
    setErr('')
    setPreview('')
    setLog(['正在应用配置（校验 → 写入 → 重启 frps，失败会自动还原）...'])
    setWarnings([])
    try {
      const r = await fetch(`/api/frp/servers/${server.id}/settings`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(toPayload(form)),
      })
      const body = await r.json().catch(() => ({}))
      setLog(body.log || [])
      if (!r.ok) {
        setErr(body.error || `HTTP ${r.status}`)
        return
      }
      setWarnings(body.warnings || [])
      setDone(true)
      setForm((f) => (f ? { ...f, token: '', dashboard_pass: '', cloudflare_dns: false } : f))
      notify(body.warnings?.length ? '配置已应用，但有部分后续步骤失败' : 'frps 配置已应用', Boolean(body.warnings?.length))
      onSaved()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy('')
    }
  }

  const sub = form?.subdomain_host.trim() || ''
  const adopted = meta ? !meta.managed : !server.managed
  const configPath = meta?.config_path || (adopted ? server.config_path : '/etc/frp/frps.toml')
  const formUsable = Boolean(form) && (!adopted || Boolean(meta?.editable))

  return (
    <ModalShell>
      <div className="flex max-h-[92dvh] w-full max-w-5xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft px-4 py-3 sm:px-5 sm:py-3.5">
          <span className="min-w-0 truncate font-semibold text-ink">
            frps 配置 · <ServerName s={server} onNavigate={onClose} />
            <span className="ml-2 hidden font-mono text-[12px] font-normal text-muted sm:inline">{configPath}</span>
          </span>
          <div className="flex items-center gap-3">
            {adopted && meta?.text_editable && (
              <Segmented
                value={mode}
                onChange={(v) => {
                  if (busy) return
                  setMode(v)
                  setPreview('')
                  setLog([])
                  setErr('')
                }}
                options={[
                  ...(meta.editable ? [{ value: 'form' as const, label: '表单' }] : []),
                  { value: 'text' as const, label: '编辑配置文件' },
                ]}
              />
            )}
            <button onClick={onClose} disabled={busy === 'save'} className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink" aria-label="关闭">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>
        {loadErr ? (
          <div className="p-5">
            <Notice tone="error">{loadErr}</Notice>
          </div>
        ) : !meta ? (
          <div className="p-5">
            <Loader2 className="h-4 w-4 animate-spin text-muted" />
          </div>
        ) : adopted && mode === 'text' ? (
          <AdoptedTextEditor server={server} reason={meta.text_editable ? (meta.editable ? '' : meta.reason || '') : meta.reason || ''} readOnly={!meta.text_editable} onSaved={onSaved} />
        ) : !formUsable || !form ? (
          <div className="p-5">
            <Notice tone="warn">{meta.reason || '无法读取该服务端的配置'}</Notice>
          </div>
        ) : (
          <div className="grid min-h-0 flex-1 gap-5 overflow-y-auto p-5 text-xs lg:grid-cols-12">
            <fieldset disabled={busy === 'save'} className="space-y-3 lg:col-span-6">
              {adopted && (
                <Notice tone="info">
                  这是接管的 frps：保存时把表单中的值写回它自己的配置文件 <span className="font-mono">{configPath}</span>
                  ，表单里没有的设置（插件、其他端口、额外选项等）原样保留，原文件自动备份；然后通过 {serviceName(server.service)} 重启，失败自动还原。注意：文件中的注释不会保留，
                  需要保留注释请使用「编辑配置文件」。
                </Notice>
              )}
              <Section
                title="基本"
                hint={
                  adopted
                    ? '修改 Token 或监听端口后，Dashbord 管理的客户端会自动更新；其他已有客户端需要你手动修改，否则会断开。'
                    : '修改 Token 或监听端口后，会自动向所有连接到它的客户端重新下发配置。'
                }
              >
                <div className="grid grid-cols-2 gap-3">
                  <Field label="监听端口（bindPort）">
                    <input className="ui-input font-mono" value={form.bind_port} onChange={(e) => set('bind_port', e.target.value)} />
                  </Field>
                  <Field label="Token">
                    <input
                      className="ui-input font-mono"
                      type="password"
                      autoComplete="new-password"
                      value={form.token}
                      onChange={(e) => set('token', e.target.value)}
                      placeholder="留空不修改"
                    />
                  </Field>
                  <Field label="TCP/UDP 可用端口" hint="可写多段，如 6000-7000,8000；已有隧道的端口必须在范围内">
                    <input className="ui-input font-mono" value={form.allow_ports} onChange={(e) => set('allow_ports', e.target.value)} placeholder="留空 = 不限制" />
                  </Field>
                  <Field label="每个客户端最多端口数">
                    <input className="ui-input font-mono" value={form.max_ports_per_client} onChange={(e) => set('max_ports_per_client', e.target.value)} placeholder="留空 = 不限制" />
                  </Field>
                </div>
              </Section>

              <Section
                title="HTTP 子域名"
                hint={
                  adopted
                    ? 'HTTP 隧道以 <名字>.<根域> 访问；接管的服务端由你自己的反代（如 Nginx / Caddy）负责 HTTPS，Dashbord 不改动它。'
                    : 'HTTP 隧道以 https://<名字>.<根域> 访问，由 Caddy 反代并签发证书。'
                }
              >
                <div className="grid grid-cols-2 gap-3">
                  <Field label="子域名根域">
                    <input className="ui-input font-mono" value={form.subdomain_host} onChange={(e) => set('subdomain_host', e.target.value)} placeholder="留空 = 不启用" />
                  </Field>
                  <Field label="vhost HTTP 端口" hint={adopted ? '留空 = 不开启' : 'Caddy 反代到这个端口'}>
                    <input className="ui-input font-mono" value={form.vhost_http_port} onChange={(e) => set('vhost_http_port', e.target.value)} placeholder={adopted ? '不开启' : ''} />
                  </Field>
                </div>
                {sub && server.subdomain_host !== sub && <div className="text-[12px] text-tone-warn">修改根域后，已有 HTTP 隧道的访问地址会随之改变。</div>}
                {sub && dnsAvailable && !adopted && (
                  <>
                    <label className="flex items-center gap-2 text-body">
                      <input type="checkbox" checked={form.cloudflare_dns} onChange={(e) => set('cloudflare_dns', e.target.checked)} />
                      写入 Cloudflare 泛解析 *.{sub}（仅 DNS，需已配置 Cloudflare）
                    </label>
                    {form.cloudflare_dns && (
                      <input className="ui-input font-mono" value={form.dns_target} onChange={(e) => set('dns_target', e.target.value)} placeholder="解析目标 IP（留空自动获取）" />
                    )}
                  </>
                )}
              </Section>

              <Section
                title="管理 API"
                hint={
                  adopted
                    ? 'Dashbord 经 SSH 读取在线客户端与流量；端口留空 = 关闭（将无法显示状态）。监听地址沿用原配置（未设置时为 127.0.0.1）。'
                    : '只监听 127.0.0.1，Dashbord 经 SSH 读取在线客户端与流量。'
                }
              >
                <div className="grid grid-cols-3 gap-3">
                  <Field label="端口">
                    <input className="ui-input font-mono" value={form.dashboard_port} onChange={(e) => set('dashboard_port', e.target.value)} placeholder={adopted ? '关闭' : ''} />
                  </Field>
                  <Field label="用户名">
                    <input className="ui-input font-mono" value={form.dashboard_user} onChange={(e) => set('dashboard_user', e.target.value)} />
                  </Field>
                  <Field label="密码">
                    <input
                      className="ui-input font-mono"
                      type="password"
                      autoComplete="new-password"
                      value={form.dashboard_pass}
                      onChange={(e) => set('dashboard_pass', e.target.value)}
                      placeholder="留空不修改"
                    />
                  </Field>
                </div>
              </Section>

              <Section title="高级">
                <div className="grid grid-cols-2 gap-3">
                  <Field label="TCP 多路复用（tcpMux）">
                    <select className="ui-input" value={form.tcp_mux} onChange={(e) => set('tcp_mux', e.target.value as Form['tcp_mux'])}>
                      <option value="default">默认（开启）</option>
                      <option value="on">开启</option>
                      <option value="off">关闭</option>
                    </select>
                  </Field>
                  <Field label="日志级别">
                    <select className="ui-input" value={form.log_level} onChange={(e) => set('log_level', e.target.value)}>
                      {adopted && <option value="">默认（info）</option>}
                      {['trace', 'debug', 'info', 'warn', 'error'].map((l) => (
                        <option key={l}>{l}</option>
                      ))}
                    </select>
                  </Field>
                  <Field label="KCP 端口（UDP）">
                    <input className="ui-input font-mono" value={form.kcp_bind_port} onChange={(e) => set('kcp_bind_port', e.target.value)} placeholder="留空 = 关闭" />
                  </Field>
                  <Field label="QUIC 端口（UDP）">
                    <input className="ui-input font-mono" value={form.quic_bind_port} onChange={(e) => set('quic_bind_port', e.target.value)} placeholder="留空 = 关闭" />
                  </Field>
                  <Field label="日志保留天数">
                    <input className="ui-input font-mono" value={form.log_max_days} onChange={(e) => set('log_max_days', e.target.value)} placeholder="默认" />
                  </Field>
                  <div className="flex items-end pb-1.5">
                    <label className="flex items-center gap-2 text-body">
                      <input type="checkbox" checked={form.tls_force} onChange={(e) => set('tls_force', e.target.checked)} /> 只接受 TLS 连接
                    </label>
                  </div>
                  {!adopted && (
                    <Field label="自定义配置（TOML，追加到末尾）" span hint="例如 [[httpPlugins]]。上方表单中的项（端口、认证、管理 API、子域名）不能在这里设置。">
                      <textarea className="ui-input h-28 font-mono" value={form.custom} onChange={(e) => set('custom', e.target.value)} spellCheck={false} />
                    </Field>
                  )}
                </div>
              </Section>

              {!adopted && (
                <Section title="防火墙">
                  <label className="flex items-center gap-2 text-body">
                    <input type="checkbox" checked={form.open_firewall} onChange={(e) => set('open_firewall', e.target.checked)} /> ufw 启用时自动放行所需端口（只新增，不会关闭旧端口）
                  </label>
                </Section>
              )}

              {err && <Notice tone="error">{err}</Notice>}
              <div className="flex justify-end gap-2">
                <button type="button" className="ui-btn" onClick={doPreview} disabled={Boolean(busy)}>
                  {busy === 'preview' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Eye className="h-3.5 w-3.5" />} {adopted ? '预览修改后的配置' : '预览 frps.toml'}
                </button>
                <button type="button" className="ui-btn ui-btn-primary" onClick={save} disabled={Boolean(busy)}>
                  {busy === 'save' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />} 保存并应用
                </button>
              </div>
            </fieldset>

            <div className="flex min-h-[320px] flex-col gap-2 lg:col-span-6">
              {preview ? (
                <pre className="min-h-0 flex-1 overflow-auto rounded-lg border border-hairline bg-surface p-3 font-mono text-[12px] leading-relaxed text-body">{preview}</pre>
              ) : log.length > 0 ? (
                <div className="flex min-h-0 flex-1 flex-col gap-2">
                  {done && <Notice tone={warnings.length ? 'warn' : 'ok'}>{warnings.length ? warnings.join('\n') : '已应用，frps 正按新配置运行'}</Notice>}
                  <pre className="min-h-0 flex-1 overflow-auto rounded-lg border border-hairline bg-surface p-3 font-mono text-[12px] leading-relaxed text-body">
                    {log.join('\n')}
                    {busy === 'save' && '\n...'}
                  </pre>
                </div>
              ) : (
                <div className="flex flex-1 items-center justify-center rounded-lg border border-dashed border-hairline p-6 text-center text-muted">
                  {adopted ? '点「预览修改后的配置」查看将写回的完整文件' : '点「预览 frps.toml」查看生成的配置'}；保存时会先校验，重启失败自动还原上一份配置。
                </div>
              )}
            </div>
          </div>
        )}
      </div>
    </ModalShell>
  )
}

const serviceName = (svc: string) =>
  svc.startsWith('docker:') ? `容器 ${svc.slice(7)}` : svc.startsWith('systemd:') ? `systemd 服务 ${svc.slice(8)}` : '原服务'

/** Edits an adopted frps's own config file as text (secrets shown as placeholders). */
function AdoptedTextEditor({ server, reason, readOnly, onSaved }: { server: FrpServer; reason: string; readOnly: boolean; onSaved: () => void }) {
  const { notify } = useShell()
  const [doc, setDoc] = useState<{ path: string; format: string; config: string } | null>(null)
  const [text, setText] = useState('')
  const [loadErr, setLoadErr] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [log, setLog] = useState<string[]>([])
  const [warnings, setWarnings] = useState<string[]>([])
  const [done, setDone] = useState(false)

  const load = () => {
    setLoadErr('')
    api<{ path: string; format: string; config: string }>(`/api/frp/servers/${server.id}/config/edit`)
      .then((r) => {
        setDoc(r)
        setText(r.config)
      })
      .catch((e) => setLoadErr(e.message))
  }
  useEffect(load, [server.id])

  const save = async () => {
    setBusy(true)
    setErr('')
    setDone(false)
    setWarnings([])
    setLog(['正在应用（校验 → 备份 → 写入 → 重启 frps，失败会自动还原）...'])
    try {
      const r = await fetch(`/api/frp/servers/${server.id}/config`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ content: text }),
      })
      const body = await r.json().catch(() => ({}))
      setLog(body.log || [])
      if (!r.ok) {
        setErr(body.error || `HTTP ${r.status}`)
        return
      }
      setWarnings(body.warnings || [])
      setDone(true)
      notify('配置已应用')
      onSaved()
      load()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  if (loadErr) {
    return (
      <div className="p-5">
        <Notice tone="error">{loadErr}</Notice>
      </div>
    )
  }
  if (!doc) {
    return (
      <div className="p-5">
        <Loader2 className="h-4 w-4 animate-spin text-muted" />
      </div>
    )
  }
  const dirty = text !== doc.config
  return (
    <div className="grid min-h-0 flex-1 gap-4 overflow-y-auto p-5 text-xs lg:grid-cols-12">
      <div className="flex min-h-[420px] flex-col gap-2 lg:col-span-7">
        {reason && <Notice tone="warn">{reason}</Notice>}
        <div className="text-[12px] text-muted">
          直接编辑 <span className="font-mono">{doc.path}</span>（{doc.format.toUpperCase()}，注释会保留）。Token 与管理 API 密码显示为
          <span className="font-mono"> __DASHBORD_HIDDEN_…__</span> 占位符，保存时自动换回原值；要修改它们，直接把占位符替换为新值。
        </div>
        <textarea
          className="ui-input min-h-0 flex-1 resize-none font-mono text-[12px] leading-relaxed"
          value={text}
          readOnly={readOnly || busy}
          onChange={(e) => {
            setText(e.target.value)
            setDone(false)
            setErr('')
          }}
          spellCheck={false}
        />
        {err && <Notice tone="error">{err}</Notice>}
        {!readOnly && (
          <div className="flex justify-end gap-2">
            <button type="button" className="ui-btn" disabled={busy || !dirty} onClick={() => setText(doc.config)}>
              撤销修改
            </button>
            <button type="button" className="ui-btn ui-btn-primary" disabled={busy || !dirty} onClick={save}>
              {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />} 保存并重启 frps
            </button>
          </div>
        )}
      </div>
      <div className="flex min-h-[320px] flex-col gap-2 lg:col-span-5">
        {log.length > 0 ? (
          <>
            {done && <Notice tone={warnings.length ? 'warn' : 'ok'}>{warnings.length ? warnings.join('\n') : '已应用，frps 正按新配置运行'}</Notice>}
            <pre className="min-h-0 flex-1 overflow-auto rounded-lg border border-hairline bg-surface p-3 font-mono text-[12px] leading-relaxed text-body">
              {log.join('\n')}
              {busy && '\n...'}
            </pre>
          </>
        ) : (
          <div className="flex flex-1 flex-col items-center justify-center gap-2 rounded-lg border border-dashed border-hairline p-6 text-center text-muted">
            <FileCode2 className="h-5 w-5" />
            保存时先用 frps verify 校验（frps 在容器内运行时跳过），备份原文件后原地写入并重启；frps 未能正常启动会自动还原并再次重启。
            <span className="flex items-center gap-1">
              <ListChecks className="h-3.5 w-3.5" /> 修改端口 / Token 后，Dashbord 管理的客户端会自动更新。
            </span>
          </div>
        )}
      </div>
    </div>
  )
}

/** Shows the frps config file currently on the host (secrets masked). */
export function ServerConfigViewer({ server, onClose }: { server: FrpServer; onClose: () => void }) {
  const [res, setRes] = useState<{ path: string; config: string } | null>(null)
  const [err, setErr] = useState('')
  useEscape(true, onClose)
  useEffect(() => {
    api<{ path: string; config: string }>(`/api/frp/servers/${server.id}/config`)
      .then(setRes)
      .catch((e) => setErr(e.message))
  }, [server.id])
  return (
    <ModalShell>
      <div className="flex max-h-[90vh] w-full max-w-3xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
        <div className="flex items-center justify-between border-b border-hairline-soft px-5 py-3.5">
          <span className="font-semibold text-ink">
            当前配置 · <ServerName s={server} onNavigate={onClose} />
            {res && <span className="ml-2 font-mono text-[12px] font-normal text-muted">{res.path}</span>}
          </span>
          <button onClick={onClose} className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink" aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="min-h-0 flex-1 overflow-auto p-5 text-xs">
          {err ? (
            <Notice tone="error">{err}</Notice>
          ) : !res ? (
            <Loader2 className="h-4 w-4 animate-spin text-muted" />
          ) : (
            <pre className="font-mono text-[12px] leading-relaxed text-body">{res.config}</pre>
          )}
        </div>
      </div>
    </ModalShell>
  )
}
