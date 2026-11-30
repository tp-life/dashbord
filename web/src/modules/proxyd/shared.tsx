import { useCallback, useEffect, useState } from 'react'
import { Loader2, X } from 'lucide-react'
import { api } from '../../api'
import { useEscape } from '../../hooks/useEscape'
import { useShell } from '../../shell/context'

export const BASE = '/api/x/proxyd'

// ---------------------------------------------------------------- types (mirror proxyd's API)

export interface GroupEntry {
  name: string
  port: number
  type?: 'url-test' | 'fallback' | 'load-balance' | 'select' | string
  subscription?: string
  nodes?: string[]
  selected?: string
  builtin?: boolean
}

export interface ImportedGroup {
  subscription: string
  name: string
  authored_name?: string
  type: string
  members: number
  proxy_members: number
  selected?: string
  selection_active?: boolean
  fallback_applied?: boolean
  select_enabled: boolean
}

export interface NodeEntry {
  name: string
  key?: string
  type: string
  subscription: string
  delay: number
  alive: boolean
  fail_reason?: string
  port: number
  tunnel?: boolean
  testing?: boolean
}

export interface PortEntry {
  port: number
  node: string
  subscription: string
  delay: number
  alive: boolean
  testing?: boolean
}

export interface SubEntry {
  name: string
  url: string
  type: string
  enabled: boolean
  port_mapping: boolean
  import_rules: boolean
  import?: { enabled: boolean; groups: number; rules: number; providers: number; skipped_rules?: number; skip_notes?: string[]; error?: string }
  state: 'disabled' | 'empty' | 'error' | 'degraded' | 'healthy'
  total: number
  alive: number
  userinfo?: { upload?: number; download?: number; total?: number; expire?: number }
}

export interface ManualNode {
  index: number
  url?: string
  type?: string
  name: string
  proxy?: Record<string, any>
}

export interface TailscaleCompat {
  enabled: boolean
  detect_enabled: boolean
  control_hosts: string[] | null
  detected_control_hosts: string[] | null
  detected_magicdns_suffixes: string[] | null
}

export interface Overview {
  mode: string
  listen: string
  mixed_port: number
  auto_port: number
  port_mapping_enabled: boolean
  adblock_enabled?: boolean
  system_proxy: boolean
  tun: { enabled: boolean; active: boolean; allowed: boolean; platform?: string; permission?: string }
  dns_preset: string
  dns_custom: boolean
  version_check?: { enabled?: boolean; current?: string; latest?: string; state?: string; url?: string; message?: string }
  autostart?: boolean
  server_time?: string
  port_range: [number, number]
  testing: boolean
  subscriptions: SubEntry[]
  imported_groups: ImportedGroup[]
  group_fallback: string
  manual_nodes: ManualNode[]
  ports: PortEntry[]
  port_assignments: PortEntry[]
  nodes: NodeEntry[]
  custom_rules: string[]
  groups: GroupEntry[]
  tailscale_compat?: TailscaleCompat
}

/** proxyd may serialize empty lists as null; normalize once so every view can rely on arrays. */
export function normalizeOverview(o: Overview): Overview {
  return {
    ...o,
    subscriptions: o.subscriptions || [],
    imported_groups: o.imported_groups || [],
    manual_nodes: o.manual_nodes || [],
    ports: o.ports || [],
    port_assignments: o.port_assignments || [],
    nodes: o.nodes || [],
    custom_rules: o.custom_rules || [],
    groups: o.groups || [],
    port_range: o.port_range || [0, 0],
  }
}

// ---------------------------------------------------------------- actions

/** Calls a dashbord → proxyd relay route; returns the response (or null on error, already reported). */
export type ActFn = <T = any>(key: string, method: string, path: string, body?: any, okMsg?: string) => Promise<T | null>

export function useAct(refresh: () => Promise<void> | void) {
  const { notify } = useShell()
  const [busy, setBusy] = useState('')
  const act = useCallback(
    async (key: string, method: string, path: string, body?: any, okMsg?: string) => {
      setBusy(key)
      try {
        const r = await api<any>(`${BASE}${path}`, { method, body: body === undefined ? undefined : JSON.stringify(body) })
        if (okMsg) notify(okMsg)
        await refresh()
        return r ?? {}
      } catch (e: any) {
        notify(e.message, true)
        return null
      } finally {
        setBusy('')
      }
    },
    [notify, refresh],
  ) as ActFn
  return { busy, act }
}

/** Loads one relay GET route, optionally polling while active. */
export function useProxydGet<T>(path: string, active: boolean, interval = 0) {
  const [data, setData] = useState<T | null>(null)
  const [err, setErr] = useState('')
  const load = useCallback(async () => {
    try {
      setData(await api<T>(`${BASE}${path}`))
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [path])
  useEffect(() => {
    if (!active) return
    load()
    if (!interval) return
    const t = setInterval(load, interval)
    return () => clearInterval(t)
  }, [active, load, interval])
  return { data, err, load, setData }
}

/** Fetches a raw (non-JSON) relay route and saves it as a file. */
export async function downloadRaw(path: string, fallbackName: string) {
  const res = await fetch(`${BASE}${path}`)
  if (!res.ok) {
    let msg = `HTTP ${res.status}`
    try {
      msg = (await res.json()).error || msg
    } catch {
      // keep status
    }
    throw new Error(msg)
  }
  const cd = res.headers.get('Content-Disposition') || ''
  const name = /filename="?([^"]+)"?/.exec(cd)?.[1] || fallbackName
  const url = URL.createObjectURL(await res.blob())
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

// ---------------------------------------------------------------- small UI pieces

export function PageTitle({ title, sub, children }: { title: string; sub?: string; children?: React.ReactNode }) {
  return (
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h1 className="text-lg font-semibold text-slate-100">{title}</h1>
        {sub && <div className="mt-0.5 text-xs text-slate-500">{sub}</div>}
      </div>
      {children && <div className="flex flex-wrap items-center gap-2">{children}</div>}
    </div>
  )
}

export function Card({ title, icon: Icon, sub, actions, children, className = '' }: { title?: string; icon?: any; sub?: string; actions?: React.ReactNode; children: React.ReactNode; className?: string }) {
  return (
    <div className={`ui-card ${className}`}>
      {title && (
        <div className="flex items-center justify-between gap-3 border-b border-slate-800 px-4 py-2.5">
          <div>
            <div className="flex items-center gap-1.5 text-xs font-semibold text-slate-200">
              {Icon && <Icon className="h-3.5 w-3.5 text-sky-400" />}
              {title}
            </div>
            {sub && <div className="mt-0.5 text-[12px] text-slate-500">{sub}</div>}
          </div>
          {actions && <div className="flex shrink-0 items-center gap-1.5">{actions}</div>}
        </div>
      )}
      {children}
    </div>
  )
}

export function Btn({
  busy,
  icon: Icon,
  children,
  onClick,
  danger,
  primary,
  disabled,
  title,
}: {
  busy?: boolean
  icon?: any
  children?: React.ReactNode
  onClick: () => void
  danger?: boolean
  primary?: boolean
  disabled?: boolean
  title?: string
}) {
  const cls = primary
    ? 'h-8 bg-indigo-600 px-3 font-medium text-white hover:bg-indigo-500'
    : danger
      ? 'h-7 px-2 text-rose-300 hover:bg-rose-500/10'
      : 'h-7 px-2 text-slate-300 hover:bg-slate-800'
  return (
    <button type="button" title={title} disabled={busy || disabled} onClick={onClick} className={`inline-flex shrink-0 items-center gap-1 rounded-md text-[12px] disabled:opacity-50 ${cls}`}>
      {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : Icon ? <Icon className="h-3.5 w-3.5" /> : null}
      {children}
    </button>
  )
}

export function OutlineBtn({ busy, icon: Icon, children, onClick, disabled }: { busy?: boolean; icon?: any; children: React.ReactNode; onClick: () => void; disabled?: boolean }) {
  return (
    <button
      type="button"
      disabled={busy || disabled}
      onClick={onClick}
      className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-slate-700 px-3 text-xs text-slate-300 hover:bg-slate-800 disabled:opacity-50"
    >
      {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : Icon ? <Icon className="h-3.5 w-3.5" /> : null}
      {children}
    </button>
  )
}

export function Segmented({ value, options, busy, onChange }: { value: string; options: { id: string; label: string }[]; busy: boolean; onChange: (id: string) => void }) {
  return (
    <div className="inline-flex rounded-lg border border-slate-700 bg-slate-950/60 p-0.5">
      {options.map((o) => (
        <button
          key={o.id}
          type="button"
          disabled={busy}
          onClick={() => o.id !== value && onChange(o.id)}
          className={`rounded-md px-3 py-1 text-[12px] font-medium transition disabled:opacity-60 ${o.id === value ? 'bg-sky-600 text-white' : 'text-slate-400 hover:text-slate-200'}`}
        >
          {o.label}
        </button>
      ))}
    </div>
  )
}

export function Toggle({ checked, busy, disabled, onChange }: { checked: boolean; busy?: boolean; disabled?: boolean; onChange: (v: boolean) => void }) {
  return (
    <button
      type="button"
      disabled={busy || disabled}
      onClick={() => onChange(!checked)}
      className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full transition disabled:opacity-50 ${checked ? 'bg-indigo-600' : 'bg-[#d1d5db]'}`}
    >
      {busy ? (
        <Loader2 className="absolute left-1/2 h-3 w-3 -translate-x-1/2 animate-spin text-white" />
      ) : (
        <span className={`inline-block h-4 w-4 rounded-full bg-white shadow-sm transition ${checked ? 'translate-x-4' : 'translate-x-0.5'}`} />
      )}
    </button>
  )
}

export function Row({ icon: Icon, title, sub, children }: { icon?: any; title: string; sub?: React.ReactNode; children?: React.ReactNode }) {
  return (
    <div className="flex items-center justify-between gap-3 px-4 py-2.5">
      <div className="flex min-w-0 items-start gap-2.5">
        {Icon && <Icon className="mt-0.5 h-4 w-4 shrink-0 text-slate-400" />}
        <div className="min-w-0">
          <div className="text-xs font-medium text-slate-200">{title}</div>
          {sub && <div className="text-[12px] text-slate-500">{sub}</div>}
        </div>
      </div>
      {children}
    </div>
  )
}

export function Stat({ label, value, alert, sub }: { label: string; value: string; alert?: boolean; sub?: string }) {
  return (
    <div className="ui-card p-3.5">
      <div className="text-[12px] text-slate-500">{label}</div>
      <div className={`mt-1 truncate text-sm font-semibold ${alert ? 'text-amber-300' : 'text-slate-100'}`}>{value}</div>
      {sub && <div className="mt-0.5 truncate text-[11px] text-slate-500">{sub}</div>}
    </div>
  )
}

export function KV({ k, v }: { k: string; v: string[] }) {
  return (
    <div className="flex gap-2">
      <span className="w-24 shrink-0 text-slate-500">{k}</span>
      <span className="min-w-0 break-all font-mono text-[12px] text-slate-300">{v.length ? v.join('、') : '—'}</span>
    </div>
  )
}

export function ErrorBox({ msg }: { msg: string }) {
  if (!msg) return null
  return <div className="rounded-xl border border-rose-500/30 bg-rose-500/5 p-3 text-xs text-rose-200">{msg}</div>
}

export function Empty({ children }: { children: React.ReactNode }) {
  return <div className="px-4 py-8 text-center text-xs text-slate-500">{children}</div>
}

export function delayCls(n: { alive: boolean; delay: number }) {
  return !n.alive ? 'text-rose-400' : n.delay < 300 ? 'text-emerald-300' : n.delay < 800 ? 'text-amber-300' : 'text-orange-400'
}

export function Delay({ n }: { n: { alive: boolean; delay: number; testing?: boolean } }) {
  return <span className={`font-mono ${n.testing ? 'text-slate-500' : delayCls(n)}`}>{n.testing ? '测速中' : n.alive ? `${n.delay} ms` : '超时'}</span>
}

/** Minimal modal used by the proxyd pages. */
export function Modal({ title, onClose, children, wide }: { title: string; onClose: () => void; children: React.ReactNode; wide?: boolean }) {
  useEscape(true, onClose)
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/70 p-4 backdrop-blur-sm">
      <div className={`flex max-h-[90vh] w-full flex-col overflow-hidden rounded-xl border border-slate-700 bg-slate-900 shadow-2xl ${wide ? 'max-w-3xl' : 'max-w-lg'}`}>
        <div className="flex items-center justify-between border-b border-slate-800 px-5 py-3">
          <span className="text-sm font-semibold text-slate-100">{title}</span>
          <button type="button" onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-100">
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-5 text-xs">{children}</div>
      </div>
    </div>
  )
}

export function Field({ label, hint, children }: { label: string; hint?: React.ReactNode; children: React.ReactNode }) {
  return (
    <div>
      <label className="ui-label">{label}</label>
      {children}
      {hint && <div className="mt-1 text-[12px] text-slate-500">{hint}</div>}
    </div>
  )
}

export function Check({ checked, onChange, children }: { checked: boolean; onChange: (v: boolean) => void; children: React.ReactNode }) {
  return (
    <label className="flex items-center gap-2 text-slate-300">
      <input type="checkbox" className="accent-sky-500" checked={checked} onChange={(e) => onChange(e.target.checked)} />
      {children}
    </label>
  )
}

export function ModalActions({ busy, onCancel, onOk, okLabel = '保存', disabled, danger }: { busy?: boolean; onCancel: () => void; onOk: () => void; okLabel?: string; disabled?: boolean; danger?: boolean }) {
  return (
    <div className="flex justify-end gap-2 pt-2">
      <button type="button" onClick={onCancel} className="h-9 rounded-lg px-3 text-slate-400 hover:bg-slate-800">
        取消
      </button>
      <button
        type="button"
        disabled={busy || disabled}
        onClick={onOk}
        className={`inline-flex h-9 items-center gap-1.5 rounded-lg px-4 font-medium text-white disabled:opacity-50 ${danger ? 'bg-rose-600 hover:bg-rose-500' : 'bg-sky-600 hover:bg-sky-500'}`}
      >
        {busy && <Loader2 className="h-3.5 w-3.5 animate-spin" />} {okLabel}
      </button>
    </div>
  )
}

export function versionCheckMessage(s?: { enabled?: boolean; state?: string; latest?: string; message?: string }) {
  if (!s) return ''
  if (!s.enabled) return '已关闭'
  switch (s.state) {
    case 'pending':
      return '等待启动检查'
    case 'checking':
      return '正在检查'
    case 'current':
      return s.latest ? `当前已是最新版本 ${s.latest}` : '当前已是最新版本'
    case 'available':
      return `发现新版本 ${s.latest}`
    case 'unsupported':
      return '当前构建版本不可比较'
    case 'failed':
      return '本次检查失败，不影响代理功能'
  }
  return s.message || ''
}

/** proxyd reports manual nodes with subscription "manual" (or empty). */
export const srcLabel = (s?: string) => (!s || s === 'manual' ? '手动' : s)
