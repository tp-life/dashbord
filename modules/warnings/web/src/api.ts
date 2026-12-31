import { api } from './runtime'

export type WarningLevel = 'notice' | 'warning' | 'critical'
export type WarningStatus = 'active' | 'paused' | 'resolved'

export interface WarningEvent {
  id: string
  warning_id: string
  kind: 'relapse' | 'resolve' | 'reopen' | 'pause' | 'resume'
  note?: string
  paused_until?: string
  at: string
}

export interface Warning {
  id: string
  text: string
  detail: string
  level: WarningLevel
  status: WarningStatus
  paused_until?: string
  scenes: string[]
  source_kind: 'manual' | 'note'
  source_note_id?: string
  source_note_deleted?: boolean
  created_at: string
  resolved_at?: string
  reflection?: string
  sort: number
  updated_at: string
  streak_days: number
  relapse_count: number
  events?: WarningEvent[]
}

export interface WarningSceneDef {
  id: string
  label: string
  desc: string
  /** Optional owning builtin feature ID (scene grays out in editor when disabled). */
  feature?: string
}

export const WARNING_SCENES: readonly WarningSceneDef[] = [
  { id: 'deploy', label: '部署实例', desc: '部署 / 重新部署确认框顶部提醒', feature: 'projects' },
  { id: 'git_push', label: 'Git 推送', desc: '项目中执行 push 前提醒', feature: 'projects' },
  { id: 'host_danger', label: '机器危险操作', desc: '机器重启、删除、执行初始化脚本前提醒', feature: 'projects' },
  { id: 'market_open', label: '打开行情', desc: '每天首次打开行情页时提醒', feature: 'market' },
  { id: 'panel_open', label: '打开面板', desc: '每天首次打开工作台时弹窗提醒' },
]

export const LEVEL_META: Record<WarningLevel, { label: string; badge: string; border: string; bg: string }> = {
  critical: {
    label: '严重',
    badge: 'bg-tone-error-soft text-tone-error',
    border: 'border-tone-error/40',
    bg: 'bg-tone-error-soft/35',
  },
  warning: {
    label: '警示',
    badge: 'bg-tone-warn-soft text-tone-warn',
    border: 'border-tone-warn/40',
    bg: 'bg-tone-warn-soft/30',
  },
  notice: {
    label: '提醒',
    badge: 'bg-surface-strong text-muted',
    border: 'border-hairline',
    bg: 'bg-surface',
  },
}

export const warningsApi = {
  list: (params?: { status?: string; scene?: string }, signal?: AbortSignal) => {
    const q = new URLSearchParams()
    if (params?.status) q.set('status', params.status)
    if (params?.scene) q.set('scene', params.scene)
    const qs = q.toString()
    return api<{ warnings: Warning[] }>(`/api/warnings${qs ? '?' + qs : ''}`, { signal }).then((r) => r.warnings || [])
  },
  get: (id: string) => api<Warning>(`/api/warnings/${encodeURIComponent(id)}`),
  create: (body: { text: string; detail?: string; level?: WarningLevel; scenes?: string[]; source_kind?: 'manual' | 'note'; source_note_id?: string }) =>
    api<Warning>('/api/warnings', { method: 'POST', body: JSON.stringify(body) }),
  patch: (id: string, body: { text?: string; detail?: string; level?: WarningLevel; scenes?: string[]; sort?: number }) =>
    api<Warning>(`/api/warnings/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(body) }),
  addEvent: (id: string, body: { kind: WarningEvent['kind']; note?: string; pause_days?: number; paused_until?: string }) =>
    api<{ warning: Warning; event: WarningEvent }>(`/api/warnings/${encodeURIComponent(id)}/events`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  remove: (id: string, fromNote = false) =>
    api<{ ok: boolean }>(`/api/warnings/${encodeURIComponent(id)}${fromNote ? '?from_note=1' : ''}`, { method: 'DELETE' }),
  detach: (id: string) => api<Warning>(`/api/warnings/${encodeURIComponent(id)}/detach`, { method: 'POST' }),
}
