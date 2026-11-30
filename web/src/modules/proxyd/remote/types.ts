// Shapes returned by proxyd's remote-access and desktop APIs (relayed under /api/x/proxyd).

export interface ServeTarget {
  port: number
  target: string
}

export interface AllowEntry {
  name?: string
  key: string
  expires_at?: string
  ports?: number[]
}

export interface SSHKey {
  name?: string
  public_key: string
  disabled: boolean
  expires_at?: string
  fingerprint: string
  type: string
  expired: boolean
  last_used_at?: string
  active: number
}

export interface PeerObservation {
  key: string
  name?: string
  online: boolean
  path: string
  endpoint?: string
  derp_region?: string
  rtt_ms?: number
  rx_bytes: number
  tx_bytes: number
  active: number
  last_handshake?: string
}

export interface ForwardStatus {
  name: string
  listen: string
  remote: string
  remote_port: number
  enabled: boolean
  running: boolean
  active: number
  derp_region?: string
  last_error?: string
}

export interface RemoteStatus {
  module_enabled: boolean
  enabled: boolean
  hybrid: boolean
  running: boolean
  error?: string
  token?: string // masked
  client_key?: string
  region?: string
  serve: number[] | null
  serve_targets: ServeTarget[] | null
  allow: AllowEntry[] | null
  allow_restricted: boolean
  temp_key?: string
  key_file: string
  custom_key_file?: string
  builtin_ssh: boolean
  shell_user?: string
  session_user: string
  ssh_auth_required: boolean
  ssh_keys: SSHKey[] | null
  web_terminal: boolean
  client_activity?: Record<string, number>
  peers: PeerObservation[] | null
  forwards: ForwardStatus[] | null
  api_listen: string
  api_loopback: boolean
}

export interface RemotePeer {
  name: string
  token: string // masked
}

export interface Probe {
  online: boolean
  rtt_ms: number
  path: string
  endpoint?: string
  derp_region?: string
  checked_at: string
  loading?: boolean
  error?: string
}

export interface AuditEntry {
  time: string
  client_key?: string
  client_name?: string
  ssh_fingerprint?: string
  ssh_key_name?: string
  target_port: number
  action: string
  reason?: string
  duration_ms?: number
  rx_bytes?: number
  tx_bytes?: number
}

export interface FileEntry {
  name: string
  path: string
  size: number
  mode: string
  mod_time: string
  is_dir: boolean
}

export interface DesktopService {
  protocol: 'rdp' | 'vnc'
  name: string
  port: number
  default_port: number
  listening: boolean
  exposed: boolean
}

export interface DesktopConnection {
  name: string
  remote: string
  protocol: 'rdp' | 'vnc'
  remote_port: number
  username?: string
  quality?: string
}

export interface DesktopSession {
  id: string
  connection_name: string
  protocol: string
  remote_port: number
  username?: string
  quality?: string
  local_address: string
  started_at: string
  active_connections: number
  path?: string
  endpoint?: string
  derp_region?: string
  rtt_ms?: number
  warming: boolean
  udp_enabled: boolean
  transport_error?: string
  launch_kind: 'download' | 'uri'
  launch_url: string
}

export interface DesktopStatus {
  services: DesktopService[]
  connections: DesktopConnection[]
  sessions: DesktopSession[]
  remote_enabled: boolean
  api_loopback: boolean
  session_idle_timeout: string
  session_max_lifetime: string
}

export const pathLabel = (o?: { path?: string; derp_region?: string }) =>
  o?.path === 'direct' ? '直连' : o?.path === 'derp' ? (o.derp_region ? `中继 · ${o.derp_region}` : '中继') : '路径未知'

export function formatTime(v?: string) {
  if (!v) return '—'
  const d = new Date(v)
  return Number.isNaN(d.getTime()) ? '—' : d.toLocaleString('zh-CN', { hour12: false })
}

export function maskKey(v?: string) {
  const t = String(v || '')
  if (!t) return '未知客户端'
  return t.length <= 20 ? t : `${t.slice(0, 11)}…${t.slice(-6)}`
}

export function maskSecret(v?: string) {
  const t = String(v || '')
  if (t.length <= 24) return t
  return `${t.slice(0, 6)}…${t.slice(-6)}`
}

export const AUDIT_ACTION: Record<string, string> = {
  connected: '建立',
  rejected: '拒绝',
  disconnected: '断开',
  ssh_authenticated: 'SSH 已认证',
  ssh_failed: 'SSH 失败',
  ssh_disconnected: 'SSH 结束',
  ssh_disconnect_requested: '请求断开',
  client_disconnect_requested: '断开客户端',
}

export function allowExpiry(e: AllowEntry | SSHKey) {
  if (!e.expires_at) return { label: '永久', expired: false }
  const left = Date.parse(e.expires_at) - Date.now()
  if (!Number.isFinite(left)) return { label: '时间无效', expired: false }
  if (left <= 0) return { label: '已过期', expired: true }
  if (left < 3_600_000) return { label: `剩余 ${Math.max(1, Math.ceil(left / 60_000))} 分钟`, expired: false }
  if (left < 86_400_000) return { label: `剩余 ${Math.ceil(left / 3_600_000)} 小时`, expired: false }
  return { label: `剩余 ${Math.ceil(left / 86_400_000)} 天`, expired: false }
}

export function parseListen(listen: string) {
  const i = listen.lastIndexOf(':')
  if (i === -1) return { host: '127.0.0.1', port: listen }
  return { host: listen.slice(0, i) || '127.0.0.1', port: listen.slice(i + 1) }
}

export const setEnvSuffix = (on: boolean) => (on ? ' -o SetEnv=TERM=xterm-256color' : '')
