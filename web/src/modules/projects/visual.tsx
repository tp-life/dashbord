import type { ReactNode } from 'react'
import type { LucideIcon } from 'lucide-react'
import type { Tone } from '../../ui/kit'
import type { HubProject } from './api'

/*
 * Colour helpers for the 项目 module: an identity colour per project (avatar) and state-tinted
 * blocks. State colours come from the tone tokens (brightened by the module's `.ui-vivid` scope).
 */

/** Identity palette: soft fill + strong glyph. Hues avoid looking like a state on their own. */
const PALETTE: { bg: string; fg: string }[] = [
  { bg: '#e0ecff', fg: '#2563eb' },
  { bg: '#ede9fe', fg: '#7c3aed' },
  { bg: '#fce7f3', fg: '#db2777' },
  { bg: '#ffedd5', fg: '#ea580c' },
  { bg: '#ccfbf1', fg: '#0d9488' },
  { bg: '#cffafe', fg: '#0891b2' },
  { bg: '#e0e7ff', fg: '#4f46e5' },
  { bg: '#ecfccb', fg: '#4d7c0f' },
  { bg: '#fae8ff', fg: '#c026d3' },
  { bg: '#e2e8f0', fg: '#475569' },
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
      className={`flex min-w-0 items-center gap-3 rounded-lg border bg-canvas px-4 py-3 text-left shadow-xs ${s.box} ${
        onClick ? 'cursor-pointer transition-[box-shadow,transform] duration-[var(--duration-base)] hover:shadow-md' : ''
      }`}
    >
      <span className={`flex h-8 w-8 shrink-0 items-center justify-center rounded-md ${s.icon}`}>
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
