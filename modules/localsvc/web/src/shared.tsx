import { AlertTriangle, Box, CheckCircle2, Cog, Container, Cpu, Link2, Loader2, Package, Terminal } from 'lucide-react'
import type { LocalKind, LocalState } from './types'

export const KIND_META: Record<LocalKind, { label: string; icon: any }> = {
  systemd: { label: 'systemd', icon: Cog },
  launchd: { label: 'launchd', icon: Cpu },
  brew: { label: 'brew', icon: Package },
  docker: { label: '容器', icon: Container },
  process: { label: '托管进程', icon: Terminal },
  attach: { label: '绑定进程', icon: Link2 },
}

export function KindTag({ kind, scope }: { kind: LocalKind; scope?: string }) {
  const meta = KIND_META[kind] || { label: kind, icon: Box }
  const Icon = meta.icon
  return (
    <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded border border-hairline bg-canvas px-1.5 text-[11px] leading-[18px] text-muted">
      <Icon className="h-3 w-3" />
      {meta.label}
      {scope === 'user' && <span className="opacity-70">· user</span>}
      {scope === 'system' && (kind === 'systemd' || kind === 'launchd') && <span className="opacity-70">· system</span>}
    </span>
  )
}

const STATE_META: Record<string, { label: string; cls: string; dot: string }> = {
  running: { label: '运行中', cls: 'bg-tone-ok-soft text-tone-ok', dot: 'bg-tone-ok-bright' },
  stopped: { label: '已停止', cls: 'bg-surface-sunken text-muted', dot: 'bg-tone-muted' },
  failed: { label: '异常退出', cls: 'bg-tone-error-soft text-tone-error', dot: 'bg-tone-error-bright' },
  starting: { label: '启动中', cls: 'bg-tone-warn-soft text-tone-warn', dot: 'bg-tone-warn-bright' },
  stopping: { label: '停止中', cls: 'bg-tone-warn-soft text-tone-warn', dot: 'bg-tone-warn-bright' },
  'not-found': { label: '不存在', cls: 'bg-tone-error-soft text-tone-error', dot: 'bg-tone-error-bright' },
  unknown: { label: '未知', cls: 'bg-surface-sunken text-muted', dot: 'bg-tone-muted' },
}

export function stateDot(state?: LocalState | string) {
  return (STATE_META[state || 'unknown'] || STATE_META.unknown).dot
}

export function StateBadge({ state }: { state?: LocalState | string }) {
  const m = STATE_META[state || 'unknown'] || STATE_META.unknown
  const Icon = state === 'running' ? CheckCircle2 : state === 'starting' || state === 'stopping' ? Loader2 : state === 'failed' || state === 'not-found' ? AlertTriangle : null
  return (
    <span className={`inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-full px-2 py-0.5 text-[12px] font-medium leading-[18px] ${m.cls}`}>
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
    return <div className={`${className} flex items-center text-[11px] text-muted-soft`}>采样中…</div>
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
  const color = p >= 90 ? 'bg-tone-error' : p >= 70 ? 'bg-tone-warn' : 'bg-tone-ok'
  return (
    <div className="ui-card p-4">
      <div className="flex items-baseline justify-between">
        <span className="text-xs text-muted">{label}</span>
        <span className="font-mono text-lg font-semibold tabular-nums text-ink">{p.toFixed(0)}%</span>
      </div>
      <div className="mt-2.5 h-1.5 overflow-hidden rounded-full bg-surface-strong">
        <div className={`h-full rounded-full ${color} transition-all`} style={{ width: `${p}%` }} />
      </div>
      {sub && <div className="mt-2 truncate font-mono text-[11px] text-muted">{sub}</div>}
    </div>
  )
}

export const btnSecondary = 'ui-btn'
export const btnPrimary = 'ui-btn ui-btn-primary'
export const btnIcon = 'ui-icon-btn h-7 w-7 shrink-0 disabled:opacity-40'
