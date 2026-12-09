import { useEffect, useState } from 'react'
import { ChevronDown, ChevronRight, Eye, Loader2, Minimize2, Network, Play, Square, X } from 'lucide-react'
import { api, isPrivateIP } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import { useShell } from '../../../shell/context'
import type { CloudflareConfig, Host, InitTask } from '../../../types'
import { InitLogPane, useInitTaskStream } from './InitTaskStream'
import { ModalShell } from '../../../ui/modal'

type TLSMode = 'caddy' | 'builtin' | 'none'

interface HeadscaleForm {
  domain: string
  tls_mode: TLSMode
  listen_port: number
  acme_email: string
  version: string
  magic_dns: boolean
  base_domain: string
  nameservers: string
  ipv4_prefix: string
  ipv6_prefix: string
  embedded_derp: boolean
  initial_user: string
  key_expiry: string
  open_firewall: boolean
  overwrite: boolean
  cloudflare_dns: boolean
  dns_target: string
}

interface Preview {
  server_url: string
  config: string
  script: string
  caddy?: string
}

const DEFAULTS: HeadscaleForm = {
  domain: '',
  tls_mode: 'caddy',
  listen_port: 8080,
  acme_email: '',
  version: 'latest',
  magic_dns: true,
  base_domain: '',
  nameservers: '1.1.1.1, 8.8.8.8',
  ipv4_prefix: '100.64.0.0/10',
  ipv6_prefix: 'fd7a:115c:a1e0::/48',
  embedded_derp: false,
  initial_user: 'admin',
  key_expiry: '24h',
  open_firewall: true,
  overwrite: false,
  cloudflare_dns: true,
  dns_target: '',
}

const TLS_MODES: { id: TLSMode; label: string; desc: string }[] = [
  { id: 'caddy', label: 'Caddy 反代（推荐）', desc: 'Caddy 自动签发 HTTPS 证书并反代到本机端口，可与其他 Caddy 站点共用 443' },
  { id: 'builtin', label: 'Headscale 内置 TLS', desc: 'Headscale 独占 80/443 并自行申请 Let’s Encrypt 证书' },
  { id: 'none', label: '仅 HTTP', desc: '直接暴露 http://域名:端口，适合测试或前面已有其他反代' },
]

const storageKey = (hostId: string) => `dashbord.headscale.${hostId}`

/** Suggest a MagicDNS suffix that Headscale accepts: a sibling of the server domain, never a parent. */
function suggestBaseDomain(domain: string): string {
  const parts = domain.trim().toLowerCase().split('.').filter(Boolean)
  if (parts.length >= 3) return ['tailnet', ...parts.slice(1)].join('.')
  return 'tailnet.internal'
}

interface Props {
  host: Host | null
  tasks: InitTask[]
  cfConfig: CloudflareConfig | null
  onTasksChange: () => void
  onClose: () => void
  onDone: () => void
}

export function HeadscaleModal({ host, tasks, cfConfig, onTasksChange, onClose, onDone }: Props) {
  const { openPanelSettings } = useShell()
  const [form, setForm] = useState<HeadscaleForm>(DEFAULTS)
  const [advanced, setAdvanced] = useState(false)
  const [activeTaskId, setActiveTaskId] = useState('')
  const [preview, setPreview] = useState<Preview | null>(null)
  const [previewTab, setPreviewTab] = useState<'config' | 'caddy' | 'script'>('config')
  const [previewing, setPreviewing] = useState(false)
  const [formErr, setFormErr] = useState('')
  const stream = useInitTaskStream(activeTaskId, { onDone, onTasksChange })
  const { logs, running, state } = stream

  useEscape(Boolean(host), onClose)

  useEffect(() => {
    if (!host) return
    let saved: Partial<HeadscaleForm> = {}
    try {
      saved = JSON.parse(localStorage.getItem(storageKey(host.id)) || '{}')
    } catch {
      // ignore
    }
    setForm({ ...DEFAULTS, ...saved })
    setPreview(null)
    setFormErr('')
    const existing = tasks.find(
      (t) => t.host_id === host.id && t.status === 'running' && t.script_names?.some((n) => n.startsWith('Headscale')),
    )
    setActiveTaskId(existing?.id || '')
    stream.reset(Boolean(existing))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [host?.id])

  if (!host) return null

  const set = <K extends keyof HeadscaleForm>(k: K, v: HeadscaleForm[K]) => {
    setForm((f) => ({ ...f, [k]: v }))
    setPreview(null)
    setFormErr('')
  }

  const payload = () => ({
    ...form,
    domain: form.domain.trim(),
    base_domain: form.base_domain.trim() || suggestBaseDomain(form.domain),
    nameservers: form.nameservers
      .split(/[\s,]+/)
      .map((s) => s.trim())
      .filter(Boolean),
    listen_port: Number(form.listen_port) || 8080,
    embedded_derp: form.tls_mode === 'none' ? false : form.embedded_derp,
    cloudflare_dns: Boolean(cfConfig?.configured) && form.cloudflare_dns,
  })

  const loadPreview = async () => {
    setPreviewing(true)
    try {
      const p = await api<Preview>('/api/headscale/preview', { method: 'POST', body: JSON.stringify(payload()) })
      setPreview(p)
      setPreviewTab('config')
      setFormErr('')
    } catch (e: any) {
      setFormErr(e.message)
    } finally {
      setPreviewing(false)
    }
  }

  const start = async () => {
    if (!form.domain.trim()) {
      setFormErr('请填写服务域名')
      return
    }
    setFormErr('')
    setPreview(null)
    stream.begin()
    try {
      const body = payload()
      const created = await api<InitTask>(`/api/hosts/${host.id}/headscale`, { method: 'POST', body: JSON.stringify(body) })
      localStorage.setItem(storageKey(host.id), JSON.stringify(form))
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

  const hostIsPublic =
    /^(\d{1,3}\.){3}\d{1,3}$/.test(host.host.trim()) && !isPrivateIP(host.host) && !/^100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7])\./.test(host.host.trim())
  const serverUrl = form.tls_mode === 'none' ? `http://${form.domain || '域名'}:${form.listen_port}` : `https://${form.domain || '域名'}`
  const disabled = running

  return (
    <ModalShell>
      <div className="flex max-h-[92dvh] w-full max-w-5xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl sm:max-h-[90dvh]">
        <div className="flex items-center justify-between gap-2 border-b border-hairline-soft px-4 py-3 sm:px-5 sm:py-3.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <Network className="h-4 w-4 shrink-0 text-tone-info" />
            <span className="truncate font-semibold text-ink">
              一键安装 Headscale · {host.name} ({host.host})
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
            <button onClick={onClose} className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink" aria-label="关闭">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        <div className="grid min-h-0 flex-1 grid-cols-1 gap-4 overflow-y-auto p-4 sm:p-5 lg:grid-cols-12 lg:overflow-hidden">
          <fieldset disabled={disabled} className="flex min-h-0 flex-col gap-3 pr-1 text-xs lg:col-span-5 lg:overflow-y-auto">
            <div>
              <label className="mb-1 block text-muted">服务域名 *</label>
              <input
                className="ui-input"
                placeholder="hs.example.com"
                value={form.domain}
                onChange={(e) => set('domain', e.target.value)}
              />
              <div className="mt-1 text-[12px] text-muted">
                客户端接入地址：<span className="font-mono text-body">{serverUrl}</span>
              </div>
            </div>

            {cfConfig?.configured ? (
              <div className="rounded-lg border border-hairline bg-tone-warn-soft p-2.5">
                <label className="flex items-center gap-2 text-ink">
                  <input
                    type="checkbox"
                    className=""
                    checked={form.cloudflare_dns}
                    onChange={(e) => set('cloudflare_dns', e.target.checked)}
                  />
                  自动写入 Cloudflare DNS 解析（仅 DNS，不开代理）
                </label>
                {form.cloudflare_dns ? (
                  <div className="mt-2">
                    <label className="mb-1 block text-muted">解析目标 IP（可选，留空自动获取）</label>
                    <input
                      className="ui-input"
                      placeholder={hostIsPublic ? `${host.host}（机器地址）` : '自动探测目标机器公网 IP'}
                      value={form.dns_target}
                      onChange={(e) => set('dns_target', e.target.value)}
                    />
                    <div className="mt-1 text-[12px] text-muted">
                      {hostIsPublic
                        ? '默认解析到机器地址；仅当入口 IP 与机器地址不同时才需要填写。'
                        : '机器地址不是公网 IP，安装时会通过 SSH 在目标机器上探测其公网出口 IP；若入口与出口不同（如端口转发）请手动填写。'}
                    </div>
                  </div>
                ) : (
                  <div className="mt-1 text-[12px] text-muted">未勾选：请自行将域名解析到这台机器，否则证书无法签发。</div>
                )}
              </div>
            ) : (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface px-2.5 py-2 text-[12px] text-muted">
                <span>未配置 Cloudflare，需自行将域名解析到这台机器；配置 Token 后可自动写入解析。</span>
                <button type="button" onClick={() => openPanelSettings('cloudflare')} className="shrink-0 font-medium text-primary hover:underline">
                  前往面板设置配置 →
                </button>
              </div>
            )}

            <div>
              <label className="mb-1 block text-muted">HTTPS / 暴露方式</label>
              <div className="space-y-1.5">
                {TLS_MODES.map((m) => (
                  <label
                    key={m.id}
                    className={`flex cursor-pointer items-start gap-2.5 rounded-lg border p-2.5 transition ${
                      form.tls_mode === m.id ? 'border-hairline-strong bg-tone-info-soft' : 'border-hairline-soft bg-surface hover:border-hairline'
                    }`}
                  >
                    <input
                      type="radio"
                      name="hs-tls"
                      className="mt-0.5"
                      checked={form.tls_mode === m.id}
                      onChange={() => set('tls_mode', m.id)}
                    />
                    <div>
                      <div className="font-medium text-ink">{m.label}</div>
                      <div className="mt-0.5 text-[12px] text-muted">{m.desc}</div>
                    </div>
                  </label>
                ))}
              </div>
            </div>

            <div className="grid grid-cols-2 gap-2.5">
              {form.tls_mode !== 'builtin' ? (
                <div>
                  <label className="mb-1 block text-muted">{form.tls_mode === 'caddy' ? '本机监听端口' : '公网监听端口'}</label>
                  <input
                    type="number"
                    className="ui-input"
                    value={form.listen_port}
                    onChange={(e) => set('listen_port', Number(e.target.value))}
                  />
                </div>
              ) : (
                <div>
                  <label className="mb-1 block text-muted">ACME 邮箱（可选）</label>
                  <input
                    className="ui-input"
                    placeholder="ops@example.com"
                    value={form.acme_email}
                    onChange={(e) => set('acme_email', e.target.value)}
                  />
                </div>
              )}
              <div>
                <label className="mb-1 block text-muted">版本</label>
                <input className="ui-input" placeholder="latest（0.29.x）/ 0.29.8" value={form.version} onChange={(e) => set('version', e.target.value)} />
              </div>
            </div>

            <div className="rounded-lg border border-hairline-soft bg-surface p-2.5">
              <label className="flex items-center gap-2 text-ink">
                <input type="checkbox" className="" checked={form.magic_dns} onChange={(e) => set('magic_dns', e.target.checked)} />
                启用 MagicDNS
              </label>
              <div className="mt-2 grid grid-cols-2 gap-2.5">
                <div>
                  <label className="mb-1 block text-muted">MagicDNS 基础域名</label>
                  <input
                    className="ui-input"
                    placeholder={suggestBaseDomain(form.domain)}
                    value={form.base_domain}
                    onChange={(e) => set('base_domain', e.target.value)}
                  />
                </div>
                <div>
                  <label className="mb-1 block text-muted">下发 DNS 服务器</label>
                  <input className="ui-input" value={form.nameservers} onChange={(e) => set('nameservers', e.target.value)} />
                </div>
              </div>
              <div className="mt-1 text-[12px] text-muted">基础域名不能等于服务域名或其上级域名（Headscale 限制）。</div>
            </div>

            <div className="grid grid-cols-2 gap-2.5">
              <div>
                <label className="mb-1 block text-muted">初始用户（留空则不创建）</label>
                <input className="ui-input" placeholder="admin" value={form.initial_user} onChange={(e) => set('initial_user', e.target.value)} />
              </div>
              <div>
                <label className="mb-1 block text-muted">预授权密钥有效期</label>
                <input className="ui-input" placeholder="24h" value={form.key_expiry} onChange={(e) => set('key_expiry', e.target.value)} />
              </div>
            </div>

            <button
              type="button"
              onClick={() => setAdvanced((v) => !v)}
              className="flex items-center gap-1 self-start text-[12px] text-muted hover:text-ink"
            >
              {advanced ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />} 高级选项
            </button>
            {advanced && (
              <div className="space-y-2.5 rounded-lg border border-hairline-soft bg-surface p-2.5">
                <div className="grid grid-cols-2 gap-2.5">
                  <div>
                    <label className="mb-1 block text-muted">IPv4 地址池</label>
                    <input className="ui-input" value={form.ipv4_prefix} onChange={(e) => set('ipv4_prefix', e.target.value)} />
                  </div>
                  <div>
                    <label className="mb-1 block text-muted">IPv6 地址池（留空禁用）</label>
                    <input className="ui-input" value={form.ipv6_prefix} onChange={(e) => set('ipv6_prefix', e.target.value)} />
                  </div>
                </div>
                <label className={`flex items-center gap-2 ${form.tls_mode === 'none' ? 'text-muted-soft' : 'text-ink'}`}>
                  <input
                    type="checkbox"
                    className=""
                    disabled={form.tls_mode === 'none'}
                    checked={form.embedded_derp && form.tls_mode !== 'none'}
                    onChange={(e) => set('embedded_derp', e.target.checked)}
                  />
                  启用内置 DERP 中继（额外占用 3478/udp，需 HTTPS）
                </label>
                <label className="flex items-center gap-2 text-ink">
                  <input type="checkbox" className="" checked={form.open_firewall} onChange={(e) => set('open_firewall', e.target.checked)} />
                  ufw 启用时自动放行所需端口
                </label>
                <label className="flex items-center gap-2 text-ink">
                  <input type="checkbox" className="" checked={form.overwrite} onChange={(e) => set('overwrite', e.target.checked)} />
                  覆盖已有的非面板管理 config.yaml（先自动备份）
                </label>
              </div>
            )}

            {formErr && <div className="rounded-lg border border-hairline bg-tone-error-soft px-2.5 py-2 text-tone-error">{formErr}</div>}

            <div className="flex gap-2">
              <button
                type="button"
                onClick={loadPreview}
                disabled={previewing || !form.domain.trim()}
                className="flex items-center gap-1.5 rounded-lg border border-hairline bg-surface-strong px-3 py-2.5 text-xs text-ink hover:bg-surface-strong disabled:opacity-50"
                title="预览将要写入的配置与执行的脚本"
              >
                {previewing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Eye className="h-3.5 w-3.5" />} 预览
              </button>
              <button
                type="button"
                onClick={start}
                disabled={!form.domain.trim()}
                className="ui-btn ui-btn-primary"
              >
                {running ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                {running ? '后台安装中...' : '开始安装'}
              </button>
            </div>
          </fieldset>

          <div className="flex min-h-[320px] flex-col gap-2 lg:col-span-7">
            {preview ? (
              <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border border-hairline-soft ui-code">
                <div className="flex shrink-0 items-center gap-1 border-b border-hairline-soft px-2 py-1.5 text-xs">
                  {(['config', 'caddy', 'script'] as const)
                    .filter((t) => t !== 'caddy' || preview.caddy)
                    .map((t) => (
                      <button
                        key={t}
                        onClick={() => setPreviewTab(t)}
                        className={`rounded px-2 py-1 ${previewTab === t ? 'bg-surface-strong text-ink' : 'text-muted hover:text-ink'}`}
                      >
                        {t === 'config' ? 'config.yaml' : t === 'caddy' ? 'headscale.caddy' : '安装脚本'}
                      </button>
                    ))}
                  <button onClick={() => setPreview(null)} className="ml-auto rounded p-1 text-muted hover:text-ink" title="关闭预览">
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
                <pre className="flex-1 overflow-auto p-3.5 font-mono text-[12px] leading-relaxed text-body">
                  {previewTab === 'config' ? preview.config : previewTab === 'caddy' ? preview.caddy : preview.script}
                </pre>
              </div>
            ) : (
              <div className="flex min-h-0 flex-1 flex-col">
                <InitLogPane
                  logs={logs}
                  running={running}
                  state={state}
                  successText="Headscale 安装完成"
                  empty="填写域名后点击「开始安装」；安装在后台执行，关闭弹窗不会中断"
                  highlight={(m) => (m.includes('预授权密钥') || m.includes('tailscale up') || m.includes('控制服务器地址') ? 'text-tone-ok' : '')}
                />
              </div>
            )}
            {running && (
              <button
                onClick={cancel}
                className="flex items-center justify-center gap-1 self-end rounded-lg border border-hairline bg-tone-error-soft px-3 py-1.5 text-xs text-tone-error hover:opacity-90/25 lg:flex"
              >
                <Square className="h-3.5 w-3.5" /> 中止安装
              </button>
            )}
          </div>
        </div>
      </div>
    </ModalShell>
  )
}
