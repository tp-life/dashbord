import { useEffect, useState } from 'react'
import { ChevronDown, ChevronRight, Eye, Loader2, Minimize2, Play, Smartphone, Square, X } from 'lucide-react'
import { api, isPrivateIP } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import { useShell } from '../../../shell/context'
import type { CloudflareConfig, Host, InitTask } from '../../../types'
import { InitLogPane, useInitTaskStream } from './InitTaskStream'
import { ModalShell } from '../../../ui/modal'

type Source = 'auto' | 'release' | 'url'

/** Persisted per host in localStorage (never the password). */
interface SavedForm {
  domain: string
  tz: string
  port: number
  source: Source
  binary_url: string
  allow_exec: boolean
  cloudflare_dns: boolean
  dns_target: string
  push_sync: boolean
}

interface Preview {
  url: string
  unit: string
  caddy: string
  local_os: string
  local_arch: string
  sync: { available: boolean; bucket?: string; provider?: string; reason?: string }
}

const TASK_PREFIX = '部署 Dashbord 服务器'
const MIN_PASSWORD = 8

const browserTZ = () => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai'
  } catch {
    return 'Asia/Shanghai'
  }
}

const defaults = (): SavedForm => ({
  domain: '',
  tz: browserTZ(),
  port: 9527,
  source: 'auto',
  binary_url: '',
  allow_exec: false,
  cloudflare_dns: true,
  dns_target: '',
  push_sync: true,
})

const SOURCES: { id: Source; label: string; desc: string }[] = [
  { id: 'auto', label: '自动（推荐）', desc: '本机与目标同为 Linux 且架构一致时上传本机程序（版本一致），否则下载最新 Release' },
  { id: 'release', label: '下载最新 Release', desc: '在目标机器上从 GitHub 下载对应架构的安装包' },
  { id: 'url', label: '自定义下载地址', desc: '.tar.gz 安装包或单个程序文件的 http(s) 地址' },
]

const storageKey = (hostId: string) => `dashbord.dashbord-server.${hostId}`

interface Props {
  host: Host | null
  tasks: InitTask[]
  cfConfig: CloudflareConfig | null
  onTasksChange: () => void
  onClose: () => void
  onDone: () => void
}

export function DashbordServerModal({ host, tasks, cfConfig, onTasksChange, onClose, onDone }: Props) {
  const { openPanelSettings } = useShell()
  const [form, setForm] = useState<SavedForm>(defaults)
  const [password, setPassword] = useState('')
  const [password2, setPassword2] = useState('')
  const [advanced, setAdvanced] = useState(false)
  const [activeTaskId, setActiveTaskId] = useState('')
  const [info, setInfo] = useState<Preview | null>(null)
  const [preview, setPreview] = useState<'unit' | 'caddy' | null>(null)
  const [formErr, setFormErr] = useState('')
  const stream = useInitTaskStream(activeTaskId, { onDone, onTasksChange })
  const { logs, running, state } = stream

  useEscape(Boolean(host), onClose)

  useEffect(() => {
    if (!host) return
    let saved: Partial<SavedForm> = {}
    try {
      saved = JSON.parse(localStorage.getItem(storageKey(host.id)) || '{}')
    } catch {
      // ignore
    }
    setForm({ ...defaults(), ...saved })
    setPassword('')
    setPassword2('')
    setPreview(null)
    setFormErr('')
    const existing = tasks.find(
      (t) => t.host_id === host.id && t.status === 'running' && t.script_names?.some((n) => n.startsWith(TASK_PREFIX)),
    )
    setActiveTaskId(existing?.id || '')
    stream.reset(Boolean(existing))
    // Sync availability does not depend on the form; load it once per open.
    api<Preview>('/api/dashbord-server/preview', {
      method: 'POST',
      body: JSON.stringify({ options: { domain: 'example.com' } }),
    })
      .then(setInfo)
      .catch(() => setInfo(null))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [host?.id])

  if (!host) return null

  const set = <K extends keyof SavedForm>(k: K, v: SavedForm[K]) => {
    setForm((f) => ({ ...f, [k]: v }))
    setPreview(null)
    setFormErr('')
  }

  const syncAvailable = Boolean(info?.sync.available)

  const payload = () => ({
    options: {
      domain: form.domain.trim(),
      port: Number(form.port) || 9527,
      tz: form.tz.trim(),
      source: form.source,
      binary_url: form.source === 'url' ? form.binary_url.trim() : '',
      allow_exec: form.allow_exec,
    },
    cloudflare_dns: Boolean(cfConfig?.configured) && form.cloudflare_dns,
    dns_target: form.dns_target.trim(),
    push_sync: syncAvailable && form.push_sync,
  })

  const validate = (): string => {
    if (!form.domain.trim()) return '请填写访问域名'
    if (password.trim().length < MIN_PASSWORD) return `访问口令至少 ${MIN_PASSWORD} 位`
    if (password !== password2) return '两次输入的口令不一致'
    if (form.source === 'url' && !/^https?:\/\//.test(form.binary_url.trim())) return '请填写以 http(s):// 开头的下载地址'
    return ''
  }

  const showPreview = async (which: 'unit' | 'caddy') => {
    if (!form.domain.trim()) {
      setFormErr('请先填写访问域名')
      return
    }
    try {
      const p = await api<Preview>('/api/dashbord-server/preview', { method: 'POST', body: JSON.stringify(payload()) })
      setInfo(p)
      setPreview(which)
      setFormErr('')
    } catch (e: any) {
      setFormErr(e.message)
    }
  }

  const start = async () => {
    const err = validate()
    if (err) {
      setFormErr(err)
      return
    }
    setFormErr('')
    setPreview(null)
    stream.begin()
    try {
      const created = await api<InitTask>(`/api/hosts/${host.id}/dashbord-server`, {
        method: 'POST',
        body: JSON.stringify({ ...payload(), panel_password: password }),
      })
      localStorage.setItem(storageKey(host.id), JSON.stringify(form))
      setPassword('')
      setPassword2('')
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
  const url = `https://${form.domain.trim() || '域名'}`

  return (
    <ModalShell>
      <div className="flex max-h-[92dvh] w-full max-w-5xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl sm:max-h-[90dvh]">
        <div className="flex items-center justify-between gap-2 border-b border-hairline-soft px-4 py-3 sm:px-5 sm:py-3.5">
          <div className="flex min-w-0 items-center gap-2.5">
            <Smartphone className="h-4 w-4 shrink-0 text-tone-info" />
            <span className="truncate font-semibold text-ink">
              部署 Dashbord 服务器 · {host.name} ({host.host})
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
          <fieldset disabled={running} className="flex min-h-0 flex-col gap-3 pr-1 text-xs lg:col-span-5 lg:overflow-y-auto">
            <div className="rounded-lg border border-hairline-soft bg-surface px-2.5 py-2 text-[12px] text-muted">
              以服务器模式安装 Dashbord（systemd，仅监听本机回环地址），由 Caddy 提供 HTTPS。之后电脑与手机浏览器都可访问；手机上可「添加到主屏幕」。
            </div>

            <div>
              <label className="mb-1 block text-muted">访问域名 *</label>
              <input className="ui-input" placeholder="dash.example.com" value={form.domain} onChange={(e) => set('domain', e.target.value)} />
              <div className="mt-1 text-[12px] text-muted">
                访问地址：<span className="font-mono text-body">{url}</span>
              </div>
            </div>

            {cfConfig?.configured ? (
              <div className="rounded-lg border border-hairline bg-tone-warn-soft p-2.5">
                <label className="flex items-center gap-2 text-ink">
                  <input type="checkbox" checked={form.cloudflare_dns} onChange={(e) => set('cloudflare_dns', e.target.checked)} />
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
                  </div>
                ) : (
                  <div className="mt-1 text-[12px] text-muted">未勾选：请自行将域名解析到这台机器，否则证书无法签发。</div>
                )}
              </div>
            ) : (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface px-2.5 py-2 text-[12px] text-muted">
                <span>未配置 Cloudflare，需自行将域名解析到这台机器。</span>
                <button type="button" onClick={() => openPanelSettings('cloudflare')} className="shrink-0 font-medium text-primary hover:underline">
                  前往面板设置配置 →
                </button>
              </div>
            )}

            <div className="grid grid-cols-2 gap-2.5">
              <div>
                <label className="mb-1 block text-muted">访问口令 *（至少 {MIN_PASSWORD} 位）</label>
                <input type="password" autoComplete="new-password" className="ui-input" value={password} onChange={(e) => { setPassword(e.target.value); setFormErr('') }} />
              </div>
              <div>
                <label className="mb-1 block text-muted">确认口令 *</label>
                <input type="password" autoComplete="new-password" className="ui-input" value={password2} onChange={(e) => { setPassword2(e.target.value); setFormErr('') }} />
              </div>
            </div>
            <div className="-mt-1.5 text-[12px] text-muted">面板会暴露在公网上，口令仅通过 SSH 发送给新实例，本机不保存。重新安装时若已设置过口令则保持不变。</div>

            <div className="rounded-lg border border-hairline-soft bg-surface p-2.5">
              <label className={`flex items-center gap-2 ${syncAvailable ? 'text-ink' : 'text-muted'}`}>
                <input type="checkbox" disabled={!syncAvailable} checked={syncAvailable && form.push_sync} onChange={(e) => set('push_sync', e.target.checked)} />
                加入同步（笔记、日程、阅读、行情等与本机互通）
              </label>
              <div className="mt-1 text-[12px] text-muted">
                {syncAvailable ? (
                  <>
                    使用本机的同步存储（{info?.sync.provider} · {info?.sync.bucket}）与同步口令；服务器作为新设备加入，不同步 proxyd 与组网设置。
                  </>
                ) : (
                  <>
                    {info?.sync.reason || '本机尚未配置同步'}。
                    <button type="button" onClick={() => openPanelSettings('sync')} className="ml-1 font-medium text-primary hover:underline">
                      前往配置同步 →
                    </button>
                  </>
                )}
              </div>
            </div>

            <button type="button" onClick={() => setAdvanced((v) => !v)} className="flex items-center gap-1 self-start text-muted hover:text-ink">
              {advanced ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />} 高级选项
            </button>
            {advanced && (
              <div className="flex flex-col gap-3">
                <div className="grid grid-cols-2 gap-2.5">
                  <div>
                    <label className="mb-1 block text-muted">时区（TZ）</label>
                    <input className="ui-input" placeholder="Asia/Shanghai" value={form.tz} onChange={(e) => set('tz', e.target.value)} />
                  </div>
                  <div>
                    <label className="mb-1 block text-muted">本机监听端口</label>
                    <input type="number" className="ui-input" value={form.port} onChange={(e) => set('port', Number(e.target.value))} />
                  </div>
                </div>
                <div>
                  <label className="mb-1 block text-muted">程序来源</label>
                  <div className="space-y-1.5">
                    {SOURCES.map((s) => (
                      <label
                        key={s.id}
                        className={`flex cursor-pointer items-start gap-2.5 rounded-lg border p-2.5 transition ${
                          form.source === s.id ? 'border-hairline-strong bg-tone-info-soft' : 'border-hairline-soft bg-surface hover:border-hairline'
                        }`}
                      >
                        <input type="radio" name="ds-source" className="mt-0.5" checked={form.source === s.id} onChange={() => set('source', s.id)} />
                        <div>
                          <div className="font-medium text-ink">{s.label}</div>
                          <div className="mt-0.5 text-[12px] text-muted">{s.desc}</div>
                        </div>
                      </label>
                    ))}
                  </div>
                  {form.source === 'url' && (
                    <input
                      className="ui-input mt-2"
                      placeholder="https://…/dashbord_linux_amd64.tar.gz"
                      value={form.binary_url}
                      onChange={(e) => set('binary_url', e.target.value)}
                    />
                  )}
                </div>
                <div className="rounded-lg border border-hairline bg-tone-error-soft p-2.5">
                  <label className="flex items-center gap-2 text-ink">
                    <input type="checkbox" checked={form.allow_exec} onChange={(e) => set('allow_exec', e.target.checked)} />
                    开放高危能力（DASHBORD_ALLOW_EXEC=1）
                  </label>
                  <div className="mt-1 text-[12px] text-muted">
                    允许在服务器上管理本机服务、运行项目脚本与代码、浏览文件。拿到口令的人即可在服务器上执行命令，不需要时请保持关闭。
                  </div>
                </div>
              </div>
            )}

            {formErr && <div className="rounded-lg bg-tone-error-soft px-2.5 py-2 text-tone-error">{formErr}</div>}

            <div className="mt-auto flex items-center justify-end gap-2 pt-1">
              <button type="button" onClick={() => showPreview('unit')} className="ui-btn">
                <Eye className="h-4 w-4" /> 预览配置
              </button>
              <button type="button" onClick={start} disabled={!form.domain.trim()} className="ui-btn ui-btn-primary">
                {running ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                {running ? '后台部署中...' : '开始部署'}
              </button>
            </div>
          </fieldset>

          <div className="flex min-h-[320px] flex-col gap-2 lg:col-span-7">
            {preview && info ? (
              <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border border-hairline-soft ui-code">
                <div className="flex shrink-0 items-center gap-1 border-b border-hairline-soft px-2 py-1.5 text-xs">
                  {(['unit', 'caddy'] as const).map((t) => (
                    <button
                      key={t}
                      onClick={() => setPreview(t)}
                      className={`rounded px-2 py-1 ${preview === t ? 'bg-surface-strong text-ink' : 'text-muted hover:text-ink'}`}
                    >
                      {t === 'unit' ? 'dashbord.service' : 'dashbord-panel.caddy'}
                    </button>
                  ))}
                  <button onClick={() => setPreview(null)} className="ml-auto rounded p-1 text-muted hover:text-ink" title="关闭预览">
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
                <pre className="flex-1 overflow-auto p-3.5 font-mono text-[12px] leading-relaxed text-body">
                  {preview === 'unit' ? info.unit : info.caddy}
                </pre>
              </div>
            ) : (
              <div className="flex min-h-0 flex-1 flex-col">
                <InitLogPane
                  logs={logs}
                  running={running}
                  state={state}
                  successText="Dashbord 服务器部署完成"
                  empty="填写域名与访问口令后点击「开始部署」；部署在后台执行，关闭弹窗不会中断"
                  highlight={(m) => (m.startsWith('完成：') || m.includes('HTTPS 访问正常') ? 'text-tone-ok' : '')}
                />
              </div>
            )}
            {running && (
              <button
                onClick={cancel}
                className="flex items-center justify-center gap-1 self-end rounded-lg border border-hairline bg-tone-error-soft px-3 py-1.5 text-xs text-tone-error hover:opacity-90"
              >
                <Square className="h-3.5 w-3.5" /> 中止部署
              </button>
            )}
          </div>
        </div>
      </div>
    </ModalShell>
  )
}
