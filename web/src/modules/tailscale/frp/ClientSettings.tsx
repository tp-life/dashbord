import { useEffect, useState } from 'react'
import { Eye, Loader2, Save, X } from 'lucide-react'
import { api } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import { useShell } from '../../../shell/context'
import { Notice } from '../../../ui/kit'
import { ClientName, serverLabel, type FrpClient, type FrpServer } from './FrpPages'
import { ModalShell } from '../../../ui/modal'

interface ClientSavedOptions {
  protocol?: string
  tls_enable?: boolean | null
  tcp_mux?: boolean | null
  pool_count?: number
  heartbeat_interval?: number
  heartbeat_timeout?: number
  log_level?: string
  log_max_days?: number
  login_fail_exit?: boolean | null
  dns_server?: string
  stun_server?: string
}

interface SettingsResponse {
  server_id: string
  name: string
  admin_port: number
  admin_user: string
  has_admin_pass: boolean
  options: ClientSavedOptions
  /** The password is masked; sending it back unchanged keeps the stored address. */
  proxy_url: string
  extra: string
  path: string
}

type Tri = 'default' | 'on' | 'off'

interface Form {
  server_id: string
  name: string
  admin_port: string
  admin_user: string
  admin_pass: string
  protocol: string
  tls_enable: Tri
  tcp_mux: Tri
  pool_count: string
  heartbeat_interval: string
  heartbeat_timeout: string
  log_level: string
  log_max_days: string
  login_fail_exit: boolean
  proxy_url: string
  dns_server: string
  stun_server: string
  extra: string
}

const toTri = (v?: boolean | null): Tri => (v == null ? 'default' : v ? 'on' : 'off')
const fromTri = (v: Tri): boolean | null => (v === 'default' ? null : v === 'on')
const num = (s: string) => Number(s.trim()) || 0

const toForm = (r: SettingsResponse): Form => {
  const o = r.options || {}
  return {
    server_id: r.server_id,
    name: r.name || '',
    admin_port: String(r.admin_port || 7400),
    admin_user: r.admin_user || 'admin',
    admin_pass: '',
    protocol: o.protocol || '',
    tls_enable: toTri(o.tls_enable),
    tcp_mux: toTri(o.tcp_mux),
    pool_count: o.pool_count ? String(o.pool_count) : '',
    heartbeat_interval: o.heartbeat_interval ? String(o.heartbeat_interval) : '',
    heartbeat_timeout: o.heartbeat_timeout ? String(o.heartbeat_timeout) : '',
    log_level: o.log_level || 'info',
    log_max_days: o.log_max_days ? String(o.log_max_days) : '',
    login_fail_exit: Boolean(o.login_fail_exit),
    proxy_url: r.proxy_url || '',
    dns_server: o.dns_server || '',
    stun_server: o.stun_server || '',
    extra: r.extra || '',
  }
}

const toPayload = (f: Form) => ({
  server_id: f.server_id,
  name: f.name.trim(),
  admin_port: num(f.admin_port),
  admin_user: f.admin_user.trim(),
  admin_pass: f.admin_pass,
  protocol: f.protocol,
  tls_enable: fromTri(f.tls_enable),
  tcp_mux: fromTri(f.tcp_mux),
  pool_count: num(f.pool_count),
  heartbeat_interval: num(f.heartbeat_interval),
  heartbeat_timeout: num(f.heartbeat_timeout),
  log_level: f.log_level,
  log_max_days: num(f.log_max_days),
  login_fail_exit: f.login_fail_exit,
  proxy_url: f.proxy_url.trim(),
  dns_server: f.dns_server.trim(),
  stun_server: f.stun_server.trim(),
  extra: f.extra,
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
 * Form-based frpc configuration editor (mirrors ServerSettingsModal): edits server binding,
 * client user, transport options, admin API, logging and optional extra TOML, with live preview
 * and verified restart with rollback.
 */
export function ClientSettingsModal({
  client,
  servers,
  onClose,
  onSaved,
}: {
  client: FrpClient
  servers: FrpServer[]
  onClose: () => void
  onSaved: () => void
}) {
  const { notify } = useShell()
  const [form, setForm] = useState<Form | null>(null)
  const [path, setPath] = useState('')
  const [loadErr, setLoadErr] = useState('')
  const [preview, setPreview] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState<'' | 'preview' | 'save'>('')
  const [warnings, setWarnings] = useState<string[]>([])
  const [note, setNote] = useState('')
  useEscape(busy !== 'save', onClose)

  useEffect(() => {
    api<SettingsResponse>(`/api/frp/clients/${client.id}/settings`)
      .then((r) => {
        setForm(toForm(r))
        setPath(r.path)
      })
      .catch((e) => setLoadErr(e.message))
  }, [client.id])

  const set = <K extends keyof Form>(k: K, v: Form[K]) => {
    setForm((f) => (f ? { ...f, [k]: v } : f))
    setPreview('')
    setErr('')
    setNote('')
  }

  const doPreview = async () => {
    if (!form) return
    setBusy('preview')
    setErr('')
    try {
      const r = await api<{ config: string; path: string }>(`/api/frp/clients/${client.id}/settings/preview`, {
        method: 'POST',
        body: JSON.stringify(toPayload(form)),
      })
      setPreview(r.config)
      if (r.path) setPath(r.path)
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
    setWarnings([])
    setNote('')
    try {
      const r = await api<{ note?: string; warnings?: string[]; proxy_url?: string }>(`/api/frp/clients/${client.id}/settings`, {
        method: 'PUT',
        body: JSON.stringify(toPayload(form)),
      })
      const ws = r.warnings || []
      setWarnings(ws)
      setNote(r.note || 'frpc 配置已应用')
      setForm((f) => (f ? { ...f, admin_pass: '', proxy_url: r.proxy_url ?? f.proxy_url } : f))
      notify(ws.length ? '配置已应用，但有注意事项' : r.note || 'frpc 配置已应用', ws.length > 0)
      onSaved()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy('')
    }
  }

  const selectedServer = form ? servers.find((s) => s.id === form.server_id) : undefined

  return (
    <ModalShell>
      <div className="flex max-h-[92dvh] w-full max-w-5xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
        <div className="flex items-center justify-between gap-2 border-b border-hairline-soft px-4 py-3 sm:px-5 sm:py-3.5">
          <span className="min-w-0 truncate font-semibold text-ink">
            frpc 配置 · <ClientName c={client} />
            {path && <span className="ml-2 hidden font-mono text-[12px] font-normal text-muted sm:inline">{path}</span>}
          </span>
          <button onClick={onClose} disabled={busy === 'save'} className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink" aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>

        {loadErr ? (
          <div className="p-5">
            <Notice tone="error">{loadErr}</Notice>
          </div>
        ) : !form ? (
          <div className="p-5">
            <Loader2 className="h-4 w-4 animate-spin text-muted" />
          </div>
        ) : (
          <div className="grid min-h-0 flex-1 gap-5 overflow-y-auto p-4 text-xs sm:p-5 lg:grid-cols-12">
            <fieldset disabled={busy === 'save'} className="space-y-3 lg:col-span-6">
              <Section title="连接与身份" hint="隧道配置请在「隧道」页编辑；保存此表单会校验配置并重启运行中的 frpc（失败自动还原）。">
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <Field label="连接到服务端" span>
                    <select className="ui-input" value={form.server_id} onChange={(e) => set('server_id', e.target.value)}>
                      {servers.map((s) => (
                        <option key={s.id} value={s.id}>
                          {serverLabel(s)} · {s.addr}:{s.bind_port}
                        </option>
                      ))}
                    </select>
                  </Field>
                  {selectedServer && selectedServer.has_token === false && (
                    <div className="col-span-2">
                      <Notice tone="warn">
                        {selectedServer.secret_unreadable
                          ? '该服务端的密钥无法解密，frpc 将不含 Token，建议先在「服务端」页重新填写 Token。'
                          : '该服务端未记录 Token；若服务端开启了认证将无法连接，请先在「服务端」页补充 Token。'}
                      </Notice>
                    </div>
                  )}
                  <Field label="客户端标识（user）" span hint="服务端上的隧道名称会带上这个前缀；留空表示不加前缀">
                    <input className="ui-input font-mono" value={form.name} onChange={(e) => set('name', e.target.value)} placeholder="留空 = 不加前缀" />
                  </Field>
                </div>
              </Section>

              <Section title="传输与重连">
                <div className="grid grid-cols-2 gap-3">
                  <Field label="传输协议">
                    <select className="ui-input" value={form.protocol} onChange={(e) => set('protocol', e.target.value)}>
                      <option value="">默认（tcp）</option>
                      <option value="tcp">tcp</option>
                      <option value="kcp">kcp（UDP，弱网低延迟）</option>
                      <option value="quic">quic（UDP）</option>
                      <option value="websocket">websocket</option>
                      <option value="wss">wss</option>
                    </select>
                  </Field>
                  <Field label="TLS 加密（tls.enable）">
                    <select className="ui-input" value={form.tls_enable} onChange={(e) => set('tls_enable', e.target.value as Tri)}>
                      <option value="default">默认（开启）</option>
                      <option value="on">开启</option>
                      <option value="off">关闭</option>
                    </select>
                  </Field>
                  <Field label="TCP 多路复用（tcpMux）">
                    <select className="ui-input" value={form.tcp_mux} onChange={(e) => set('tcp_mux', e.target.value as Tri)}>
                      <option value="default">默认（开启）</option>
                      <option value="on">开启</option>
                      <option value="off">关闭</option>
                    </select>
                  </Field>
                  <Field label="连接池大小（poolCount）">
                    <input className="ui-input font-mono" value={form.pool_count} onChange={(e) => set('pool_count', e.target.value)} placeholder="默认" />
                  </Field>
                  <Field label="心跳间隔（秒）">
                    <input className="ui-input font-mono" value={form.heartbeat_interval} onChange={(e) => set('heartbeat_interval', e.target.value)} placeholder="默认（30）" />
                  </Field>
                  <Field label="心跳超时（秒）">
                    <input className="ui-input font-mono" value={form.heartbeat_timeout} onChange={(e) => set('heartbeat_timeout', e.target.value)} placeholder="默认（90）" />
                  </Field>
                  <div className="col-span-2">
                    <label className="flex items-center gap-2 text-body">
                      <input type="checkbox" checked={form.login_fail_exit} onChange={(e) => set('login_fail_exit', e.target.checked)} />
                      首次登录失败时直接退出进程（默认关闭，会持续自动重连）
                    </label>
                  </div>
                </div>
              </Section>

              <Section title="网络环境（可选）" hint="这台机器连不上服务端，或点对点直连失败时再填。">
                <div className="grid grid-cols-2 gap-3">
                  <Field label="经代理连接服务端（proxyURL）" span hint="公司网络等无法直连时使用，支持 http:// 与 socks5://；kcp / quic 协议不能走代理。密码加密保存。">
                    <input
                      className="ui-input font-mono"
                      value={form.proxy_url}
                      onChange={(e) => set('proxy_url', e.target.value)}
                      placeholder="http://用户名:密码@127.0.0.1:7890"
                      autoComplete="off"
                      spellCheck={false}
                    />
                  </Field>
                  <Field label="DNS 服务器" hint="系统 DNS 解析不了服务端域名时填">
                    <input className="ui-input font-mono" value={form.dns_server} onChange={(e) => set('dns_server', e.target.value)} placeholder="默认（系统）" />
                  </Field>
                  <Field label="STUN 服务器" hint="点对点直连（xtcp）打洞用">
                    <input className="ui-input font-mono" value={form.stun_server} onChange={(e) => set('stun_server', e.target.value)} placeholder="默认，如 stun.example.com:3478" />
                  </Field>
                </div>
              </Section>

              <Section title="本地管理 API 与日志" hint="管理 API 仅监听 127.0.0.1，用于状态查询与热加载。">
                <div className="grid grid-cols-3 gap-3">
                  <Field label="管理端口">
                    <input className="ui-input font-mono" value={form.admin_port} onChange={(e) => set('admin_port', e.target.value)} />
                  </Field>
                  <Field label="用户名">
                    <input className="ui-input font-mono" value={form.admin_user} onChange={(e) => set('admin_user', e.target.value)} />
                  </Field>
                  <Field label="密码">
                    <input
                      className="ui-input font-mono"
                      type="password"
                      autoComplete="new-password"
                      value={form.admin_pass}
                      onChange={(e) => set('admin_pass', e.target.value)}
                      placeholder="留空不修改"
                    />
                  </Field>
                </div>
                <div className="grid grid-cols-2 gap-3">
                  <Field label="日志级别">
                    <select className="ui-input" value={form.log_level} onChange={(e) => set('log_level', e.target.value)}>
                      {['trace', 'debug', 'info', 'warn', 'error'].map((l) => (
                        <option key={l}>{l}</option>
                      ))}
                    </select>
                  </Field>
                  <Field label="日志保留天数">
                    <input className="ui-input font-mono" value={form.log_max_days} onChange={(e) => set('log_max_days', e.target.value)} placeholder="默认" />
                  </Field>
                </div>
              </Section>

              <Section
                title="附加配置（TOML，可选）"
                hint="原样写入 frpc.toml，用于表单未覆盖的高级项（visitor、插件、includes 等）。上方表单已配置的连接 / 认证 / 管理 API / 日志 / transport 请勿在此重复设置。"
              >
                <textarea
                  className="ui-input h-28 font-mono text-[12px]"
                  value={form.extra}
                  onChange={(e) => set('extra', e.target.value)}
                  spellCheck={false}
                  placeholder={'# 可选，例如 includes = ["/path/to/extra.toml"]'}
                />
              </Section>

              {err && <Notice tone="error">{err}</Notice>}
              {note && <Notice tone={warnings.length ? 'warn' : 'ok'}>{warnings.length ? `${note}\n${warnings.join('\n')}` : note}</Notice>}
              <div className="flex justify-end gap-2">
                <button type="button" className="ui-btn" onClick={doPreview} disabled={Boolean(busy)}>
                  {busy === 'preview' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Eye className="h-3.5 w-3.5" />} 预览 frpc.toml
                </button>
                <button type="button" className="ui-btn ui-btn-primary" onClick={save} disabled={Boolean(busy)}>
                  {busy === 'save' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />} 保存并应用
                </button>
              </div>
            </fieldset>

            <div className="flex min-h-[320px] flex-col gap-2 lg:col-span-6">
              {preview ? (
                <pre className="min-h-0 flex-1 overflow-auto rounded-lg border border-hairline bg-surface p-3 font-mono text-[12px] leading-relaxed text-body">{preview}</pre>
              ) : (
                <div className="flex flex-1 items-center justify-center rounded-lg border border-dashed border-hairline p-6 text-center text-muted">
                  点「预览 frpc.toml」查看表单生成的完整配置文件（Token 与密码已脱敏）；保存时会先执行 frpc verify 校验，重启失败自动还原上一份配置。
                </div>
              )}
            </div>
          </div>
        )}
      </div>
    </ModalShell>
  )
}
