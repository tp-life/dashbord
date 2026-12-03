import type { ReactNode } from 'react'
import type { LucideIcon } from 'lucide-react'
import type { Tone } from '../../ui/kit'
import { isRemoteRef, type HubProject } from './api'

/*
 * Colour helpers for the 项目 module: an identity colour per project (avatar) and state-tinted
 * blocks. State colours come from the tone tokens (brightened by the module's `.ui-vivid` scope).
 */

/** Identity palette: balanced hues whose soft translucent backgrounds adapt naturally to both light and dark modes. */
const PALETTE: { bg: string; fg: string }[] = [
  { bg: 'rgb(59 108 246 / 0.14)', fg: '#3b6cf6' },
  { bg: 'rgb(124 58 237 / 0.14)', fg: '#8b5cf6' },
  { bg: 'rgb(219 39 119 / 0.14)', fg: '#ec4899' },
  { bg: 'rgb(234 88 12 / 0.14)', fg: '#f97316' },
  { bg: 'rgb(13 148 136 / 0.14)', fg: '#14b8a6' },
  { bg: 'rgb(8 145 178 / 0.14)', fg: '#06b6d4' },
  { bg: 'rgb(79 70 229 / 0.14)', fg: '#6366f1' },
  { bg: 'rgb(101 163 13 / 0.15)', fg: '#65a30d' },
  { bg: 'rgb(192 38 211 / 0.14)', fg: '#d946ef' },
  { bg: 'rgb(100 116 139 / 0.16)', fg: '#64748b' },
]

function hash(s: string): number {
  let h = 0
  for (let i = 0; i < s.length; i++) h = (h * 31 + s.charCodeAt(i)) | 0
  return Math.abs(h)
}

export function projectColor(key: string) {
  return PALETTE[hash(key) % PALETTE.length]
}

/** Rounded square with the project's initial in its identity colour. */
export function ProjectAvatar({ project, size = 32, dim }: { project: Pick<HubProject, 'id' | 'name'>; size?: number; dim?: boolean }) {
  const c = projectColor(project.id || project.name)
  const ch = Array.from(project.name.trim())[0]?.toUpperCase() || '#'
  return (
    <span
      aria-hidden
      className={`inline-flex shrink-0 items-center justify-center rounded-lg font-semibold ${dim ? 'opacity-50 grayscale' : ''}`}
      style={{ width: size, height: size, background: c.bg, color: c.fg, fontSize: Math.round(size * 0.44), boxShadow: `inset 0 0 0 1px ${c.fg}22` }}
    >
      {ch}
    </span>
  )
}

/** One overall state for a project row: errors first, then pending work, then clean. */
export function projectTone(p: HubProject, stats?: { total: number; running: number; bad: number }): Tone {
  const g = p.git
  if (p.archived) return 'neutral'
  if (isRemoteRef(p)) {
    if (stats && stats.bad > 0) return 'error'
    return 'info'
  }
  if (g?.error || (g?.conflicted || 0) > 0 || (stats && stats.bad > 0)) return 'error'
  const dirty = g ? g.changed + g.untracked : 0
  if (dirty > 0 || (g && g.ahead > 0)) return 'warn'
  if (g && g.behind > 0) return 'info'
  if (g?.is_repo || (stats && stats.total > 0 && stats.running === stats.total)) return 'ok'
  return 'neutral'
}

export const TONE_STRIPE: Record<Tone, string> = {
  ok: 'before:bg-tone-ok-bright',
  warn: 'before:bg-tone-warn-bright',
  error: 'before:bg-tone-error-bright',
  info: 'before:bg-tone-info-bright',
  neutral: 'before:bg-transparent',
}

const BLOCK: Record<Tone, { box: string; icon: string; value: string }> = {
  ok: { box: 'border-tone-ok-bright/60', icon: 'bg-tone-ok-soft text-tone-ok-bright', value: 'text-tone-ok' },
  warn: { box: 'border-tone-warn-bright/70', icon: 'bg-tone-warn-soft text-tone-warn-bright', value: 'text-tone-warn' },
  error: { box: 'border-tone-error-bright/70', icon: 'bg-tone-error-soft text-tone-error-bright', value: 'text-tone-error' },
  info: { box: 'border-tone-info-bright/60', icon: 'bg-tone-info-soft text-tone-info-bright', value: 'text-tone-info' },
  neutral: { box: 'border-hairline', icon: 'bg-surface-sunken text-muted', value: 'text-ink' },
}

/** State block: white tile outlined in its state colour, with a tinted icon badge, label, value and a line of context. */
export function StatusBlock({
  tone,
  icon: Icon,
  label,
  value,
  hint,
  onClick,
}: {
  tone: Tone
  icon: LucideIcon
  label: string
  value: ReactNode
  hint?: ReactNode
  onClick?: () => void
}) {
  const s = BLOCK[tone]
  const Tag = onClick ? 'button' : 'div'
  return (
    <Tag
      type={onClick ? 'button' : undefined}
      onClick={onClick}
      className={`ui-card group flex min-w-0 items-center gap-3 px-4 py-3 text-left ${s.box} ${
        onClick ? 'ui-card-link cursor-pointer' : ''
      }`}
    >
      <span className={`flex h-9 w-9 shrink-0 items-center justify-center rounded-lg transition-transform duration-[var(--duration-base)] ease-[var(--ease-spring-snappy)] group-hover:scale-105 ${s.icon}`}>
        <Icon className="h-4 w-4" strokeWidth={2} />
      </span>
      <span className="min-w-0 flex-1">
        <span className="block text-[12px] font-medium text-muted">{label}</span>
        <span className={`mt-0.5 block truncate text-[15px] font-semibold ${s.value}`}>{value}</span>
        {hint && <span className="mt-0.5 block truncate text-[12px] text-muted">{hint}</span>}
      </span>
    </Tag>
  )
}
