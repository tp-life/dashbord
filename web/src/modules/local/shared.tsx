import { AlertTriangle, Box, CheckCircle2, Cog, Container, Cpu, Link2, Loader2, Package, Terminal } from 'lucide-react'
import type { LocalKind, LocalState } from './types'

export const KIND_META: Record<LocalKind, { label: string; icon: any; color: string }> = {
  systemd: { label: 'systemd', icon: Cog, color: 'text-sky-300 bg-sky-500/15' },
  launchd: { label: 'launchd', icon: Cpu, color: 'text-violet-300 bg-violet-500/15' },
  brew: { label: 'brew', icon: Package, color: 'text-amber-300 bg-amber-500/15' },
  docker: { label: '容器', icon: Container, color: 'text-cyan-300 bg-cyan-500/15' },
  process: { label: '托管进程', icon: Terminal, color: 'text-emerald-300 bg-emerald-500/15' },
  attach: { label: '绑定进程', icon: Link2, color: 'text-pink-300 bg-pink-500/15' },
}

export function KindTag({ kind, scope }: { kind: LocalKind; scope?: string }) {
  const meta = KIND_META[kind] || { label: kind, icon: Box, color: 'text-slate-300 bg-slate-800' }
  const Icon = meta.icon
  return (
    <span className={`inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded px-1.5 py-0.5 text-[11px] font-medium ${meta.color}`}>
      <Icon className="h-3 w-3" />
      {meta.label}
      {scope === 'user' && <span className="opacity-70">· user</span>}
      {scope === 'system' && (kind === 'systemd' || kind === 'launchd') && <span className="opacity-70">· system</span>}
    </span>
  )
}

const STATE_META: Record<string, { label: string; cls: string; dot: string }> = {
  running: { label: '运行中', cls: 'bg-emerald-500/15 text-emerald-300', dot: 'bg-emerald-400' },
  stopped: { label: '已停止', cls: 'bg-slate-800 text-slate-400', dot: 'bg-slate-500' },
  failed: { label: '异常退出', cls: 'bg-rose-500/15 text-rose-300', dot: 'bg-rose-500' },
  starting: { label: '启动中', cls: 'bg-amber-500/15 text-amber-300', dot: 'bg-amber-400' },
  stopping: { label: '停止中', cls: 'bg-amber-500/15 text-amber-300', dot: 'bg-amber-400' },
  'not-found': { label: '不存在', cls: 'bg-rose-500/15 text-rose-300', dot: 'bg-rose-500' },
  unknown: { label: '未知', cls: 'bg-slate-800 text-slate-400', dot: 'bg-slate-600' },
}

export function stateDot(state?: LocalState | string) {
  return (STATE_META[state || 'unknown'] || STATE_META.unknown).dot
}

export function StateBadge({ state }: { state?: LocalState | string }) {
  const m = STATE_META[state || 'unknown'] || STATE_META.unknown
  const Icon = state === 'running' ? CheckCircle2 : state === 'starting' || state === 'stopping' ? Loader2 : state === 'failed' || state === 'not-found' ? AlertTriangle : null
  return (
    <span className={`inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] font-medium ${m.cls}`}>
      {Icon && <Icon className={`h-2.5 w-2.5 ${state === 'starting' || state === 'stopping' ? 'animate-spin' : ''}`} />}
      {m.label}
    </span>
  )
}

export function isAbnormal(state?: string) {
  return state === 'failed' || state === 'not-found' || state === 'unknown'
}

export function formatDuration(sinceIso?: string): string {
  if (!sinceIso) return '—'
  const t = new Date(sinceIso).getTime()
  if (!t || t < 0 || Number.isNaN(t)) return '—'
  let s = Math.max(0, Math.floor((Date.now() - t) / 1000))
  const d = Math.floor(s / 86400)
  s -= d * 86400
  const h = Math.floor(s / 3600)
  s -= h * 3600
  const m = Math.floor(s / 60)
  if (d > 0) return `${d}天${h}小时`
  if (h > 0) return `${h}小时${m}分`
  if (m > 0) return `${m}分${s - m * 60}秒`
  return `${s}秒`
}

export function formatUptime(sec: number): string {
  return formatDuration(new Date(Date.now() - sec * 1000).toISOString())
}

export function formatCPU(v?: number) {
  if (v === undefined || v === null) return '—'
  return `${v < 10 ? v.toFixed(1) : Math.round(v)}%`
}

/** Tiny dependency-free sparkline. */
export function Sparkline({
  values,
  max,
  className = 'h-8 w-full',
  stroke = 'stroke-teal-400',
  fill = 'fill-teal-400/10',
}: {
  values: number[]
  max?: number
  className?: string
  stroke?: string
  fill?: string
}) {
  if (values.length < 2) {
    return <div className={`${className} flex items-center text-[11px] text-slate-600`}>采样中…</div>
  }
  const w = 100
  const h = 30
  const top = Math.max(max ?? 0, ...values, 1e-9)
  const pts = values.map((v, i) => [(i / (values.length - 1)) * w, h - (v / top) * (h - 2) - 1])
  const line = pts.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(2)},${y.toFixed(2)}`).join(' ')
  return (
    <svg viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" className={className}>
      <path d={`${line} L${w},${h} L0,${h} Z`} className={`${fill} stroke-none`} />
      <path d={line} className={`${stroke} fill-none`} strokeWidth={1.5} vectorEffect="non-scaling-stroke" />
    </svg>
  )
}

export function Meter({ pct, label, sub }: { pct: number; label: string; sub?: string }) {
  const p = Math.max(0, Math.min(100, pct || 0))
  const color = p >= 90 ? 'bg-rose-500' : p >= 70 ? 'bg-amber-400' : 'bg-teal-400'
  return (
    <div className="ui-card p-4">
      <div className="flex items-baseline justify-between">
        <span className="text-xs text-slate-400">{label}</span>
        <span className="font-mono text-lg font-semibold tabular-nums text-slate-100">{p.toFixed(0)}%</span>
      </div>
      <div className="mt-2.5 h-1.5 overflow-hidden rounded-full bg-slate-800">
        <div className={`h-full rounded-full ${color} transition-all`} style={{ width: `${p}%` }} />
      </div>
      {sub && <div className="mt-2 truncate font-mono text-[11px] text-slate-500">{sub}</div>}
    </div>
  )
}

export const btnSecondary =
  'inline-flex h-8 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border border-slate-700 bg-slate-800 px-3 text-xs font-medium text-slate-100 hover:bg-slate-700 disabled:opacity-50'
export const btnPrimary =
  'inline-flex h-8 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg bg-indigo-600 px-3 text-xs font-semibold text-white shadow hover:bg-indigo-500 disabled:opacity-50'
export const btnIcon =
  'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg text-slate-400 hover:bg-slate-800 hover:text-slate-100 disabled:opacity-40'
