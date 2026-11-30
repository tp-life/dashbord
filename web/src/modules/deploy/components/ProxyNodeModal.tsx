import { useEffect, useState } from 'react'
import { Eye, Globe2, Loader2, Minimize2, Play, Square, X } from 'lucide-react'
import { api } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import { useShell } from '../../../shell/context'
import type { Host, InitTask } from '../../../types'
import { InitLogPane, useInitTaskStream } from './InitTaskStream'

interface NodeForm {
  name: string
  port: number
  sni: string
  fingerprint: string
  address: string
  open_firewall: boolean
  overwrite: boolean
  add_to_proxyd: boolean
}

const DEFAULTS: NodeForm = {
  name: '',
  port: 443,
  sni: 'www.microsoft.com',
  fingerprint: 'chrome',
  address: '',
  open_firewall: true,
  overwrite: false,
  add_to_proxyd: true,
}

const storageKey = (hostId: string) => `dashbord.proxynode.${hostId}`

interface Props {
  host: Host | null
  tasks: InitTask[]
  onTasksChange: () => void
  onClose: () => void
  onDone: () => void
}

/** One-click VLESS-Reality (Xray) node on a VPS, optionally added to proxyd as a manual node. */
export function ProxyNodeModal({ host, tasks, onTasksChange, onClose, onDone }: Props) {
  const { connectors, openConnectors } = useShell()
  const proxydOn = connectors.some((c) => c.id === 'proxyd' && c.enabled)
  const [form, setForm] = useState<NodeForm>(DEFAULTS)
  const [activeTaskId, setActiveTaskId] = useState('')
  const [preview, setPreview] = useState<{ config: string; script: string } | null>(null)
  const [previewTab, setPreviewTab] = useState<'config' | 'script'>('config')
  const [previewing, setPreviewing] = useState(false)
  const [formErr, setFormErr] = useState('')
  const stream = useInitTaskStream(activeTaskId, { onDone, onTasksChange })
  const { logs, running, state } = stream

  useEscape(Boolean(host), onClose)

  useEffect(() => {
    if (!host) return
    let saved: Partial<NodeForm> = {}
    try {
      saved = JSON.parse(localStorage.getItem(storageKey(host.id)) || '{}')
    } catch {
      // ignore
    }
    setForm({ ...DEFAULTS, name: host.name, ...saved })
    setPreview(null)
    setFormErr('')
    const existing = tasks.find((t) => t.host_id === host.id && t.status === 'running' && t.script_names?.some((n) => n.startsWith('VLESS')))
    setActiveTaskId(existing?.id || '')
    stream.reset(Boolean(existing))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [host?.id])

  if (!host) return null

  const set = <K extends keyof NodeForm>(k: K, v: NodeForm[K]) => {
    setForm((f) => ({ ...f, [k]: v }))
    setPreview(null)
    setFormErr('')
  }
  const payload = () => ({ ...form, port: Number(form.port) || 443, add_to_proxyd: proxydOn && form.add_to_proxyd })

  const loadPreview = async () => {
    setPreviewing(true)
    try {
      setPreview(await api('/api/proxy-node/preview', { method: 'POST', body: JSON.stringify(payload()) }))
      setPreviewTab('config')
    } catch (e: any) {
      setFormErr(e.message)
    } finally {
      setPreviewing(false)
    }
  }

  const start = async () => {
    setFormErr('')
    setPreview(null)
    stream.begin()
    try {
      const created = await api<InitTask>(`/api/hosts/${host.id}/proxy-node`, { method: 'POST', body: JSON.stringify(payload()) })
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

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/70 p-4 backdrop-blur-sm">
      <div className="flex max-h-[90vh] w-full max-w-5xl flex-col overflow-hidden rounded-xl border border-slate-700/80 bg-slate-900 shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-800 px-5 py-3.5">
          <div className="flex items-center gap-2.5">
            <Globe2 className="h-4 w-4 text-cyan-400" />
            <span className="font-semibold text-slate-100">
              一键自建节点 · VLESS-Reality · {host.name} ({host.host})
            </span>
          </div>
          <div className="flex items-center gap-2">
            {running && (
              <button
                onClick={onClose}
                className="flex items-center gap-1 rounded-lg border border-indigo-500/40 bg-indigo-500/15 px-2.5 py-1 text-xs font-medium text-indigo-200 hover:bg-indigo-500/25"
                title="关闭弹窗并在后台继续执行，不会中断"
              >
                <Minimize2 className="h-3.5 w-3.5" /> 转到后台继续执行
              </button>
            )}
            <button onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-100">
              <X className="h-4 w-4" />
            </button>
          </div>
        </div>

        <div className="grid min-h-0 flex-1 gap-5 overflow-y-auto p-5 lg:grid-cols-12">
          <fieldset disabled={running} className="space-y-3.5 text-xs lg:col-span-5">
            <div className="rounded-lg border border-cyan-500/20 bg-cyan-500/5 p-3 text-[12px] leading-relaxed text-cyan-100/90">
              在目标机器上安装 Xray-core（官方脚本），配置 VLESS + Reality + XTLS Vision：无需域名和证书，客户端流量伪装成访问伪装域名的 TLS 连接。UUID 与密钥在 Dashbord 本地生成。
            </div>
            <div className="grid grid-cols-3 gap-3">
              <div className="col-span-2">
                <label className="ui-label">节点名称</label>
                <input className="ui-input" value={form.name} onChange={(e) => set('name', e.target.value)} placeholder={host.name} />
              </div>
              <div>
                <label className="ui-label">端口</label>
                <input className="ui-input font-mono" type="number" value={form.port} onChange={(e) => set('port', Number(e.target.value))} />
              </div>
            </div>
            <div className="text-[12px] text-slate-500">443 已被 Caddy 等占用时安装会中止，可改用 8443 等端口</div>
            <div className="grid grid-cols-3 gap-3">
              <div className="col-span-2">
                <label className="ui-label">伪装域名（SNI）</label>
                <input className="ui-input font-mono" value={form.sni} onChange={(e) => set('sni', e.target.value)} />
              </div>
              <div>
                <label className="ui-label">TLS 指纹</label>
                <select className="ui-select" value={form.fingerprint} onChange={(e) => set('fingerprint', e.target.value)}>
                  {['chrome', 'firefox', 'safari', 'edge', 'ios', 'random'].map((f) => (
                    <option key={f}>{f}</option>
                  ))}
                </select>
              </div>
            </div>
            <div>
              <label className="ui-label">客户端连接地址（可选）</label>
              <input className="ui-input font-mono" value={form.address} onChange={(e) => set('address', e.target.value)} placeholder="留空自动使用机器公网 IP" />
            </div>
            <label className="flex items-center gap-2 text-slate-300">
              <input type="checkbox" className="accent-cyan-500" checked={form.open_firewall} onChange={(e) => set('open_firewall', e.target.checked)} /> 自动放行防火墙端口（ufw / firewalld）
            </label>
            <label className="flex items-center gap-2 text-slate-300">
              <input type="checkbox" className="accent-cyan-500" checked={form.overwrite} onChange={(e) => set('overwrite', e.target.checked)} /> 覆盖已有的非 Dashbord 生成的 Xray 配置
            </label>
            <div className="rounded-lg border border-slate-800 bg-slate-950/50 p-3">
              <label className="flex items-center gap-2 text-slate-300">
                <input
                  type="checkbox"
                  className="accent-cyan-500"
                  disabled={!proxydOn}
                  checked={proxydOn && form.add_to_proxyd}
                  onChange={(e) => set('add_to_proxyd', e.target.checked)}
                />
                安装完成后自动加入 proxyd 手动节点
              </label>
              {!proxydOn && (
                <div className="mt-1 text-[12px] text-slate-500">
                  proxyd 未启用，
                  <button type="button" className="text-sky-300 hover:underline" onClick={() => openConnectors('proxyd')}>
                    去外部工具中配置
                  </button>
                  ；也可以复制日志中的分享链接手动导入
                </div>
              )}
            </div>
            {formErr && <div className="text-rose-400">{formErr}</div>}
            <div className="flex justify-end gap-2 pt-1">
              <button
                type="button"
                onClick={loadPreview}
                disabled={previewing}
                className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-slate-700 px-3.5 text-slate-300 hover:bg-slate-800 disabled:opacity-50"
              >
                {previewing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Eye className="h-3.5 w-3.5" />} 预览
              </button>
              <button
                type="button"
                onClick={start}
                className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-indigo-600 px-4 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
              >
                {running ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                {running ? '后台安装中...' : '开始安装'}
              </button>
            </div>
          </fieldset>

          <div className="flex min-h-[320px] flex-col gap-2 lg:col-span-7">
            {preview ? (
              <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border border-slate-800 ui-code">
                <div className="flex shrink-0 items-center gap-1 border-b border-slate-800 px-2 py-1.5 text-xs">
                  {(['config', 'script'] as const).map((t) => (
                    <button key={t} onClick={() => setPreviewTab(t)} className={`rounded px-2 py-1 ${previewTab === t ? 'bg-slate-800 text-slate-100' : 'text-slate-400 hover:text-slate-200'}`}>
                      {t === 'config' ? 'config.json' : '安装脚本'}
                    </button>
                  ))}
                  <button onClick={() => setPreview(null)} className="ml-auto rounded p-1 text-slate-500 hover:text-slate-100" title="关闭预览">
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
                <pre className="flex-1 overflow-auto p-3.5 font-mono text-[12px] leading-relaxed text-slate-300">{previewTab === 'config' ? preview.config : preview.script}</pre>
              </div>
            ) : (
              <div className="flex min-h-0 flex-1 flex-col">
                <InitLogPane
                  logs={logs}
                  running={running}
                  state={state}
                  successText="节点安装完成"
                  empty="点击「开始安装」；安装在后台执行，关闭弹窗不会中断"
                  highlight={(m) => (m.startsWith('vless://') || m.includes('分享链接') || m.includes('[proxyd]') ? 'text-emerald-300 break-all' : '')}
                />
              </div>
            )}
            {running && (
              <button
                onClick={cancel}
                className="flex items-center justify-center gap-1 self-end rounded-lg border border-rose-500/40 bg-rose-500/15 px-3 py-1.5 text-xs text-rose-300 hover:bg-rose-500/25 lg:flex"
              >
                <Square className="h-3.5 w-3.5" /> 中止安装
              </button>
            )}
          </div>
        </div>
      </div>
    </div>
  )
}
