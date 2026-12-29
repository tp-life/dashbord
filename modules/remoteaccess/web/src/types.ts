/** 远程访问前后端共享数据结构，对应 /api/remote-access 接口契约。 */

export interface DeviceIdentity {
  control_url: string
  network_id: string
  account_scope: string
  target_kind: 'node' | 'subnet'
  target_key: string
}

export interface ConnectionProfile {
  id: string
  device_id: string
  name: string
  purpose: 'terminal' | 'desktop' | 'files'
  protocol: 'ssh' | 'tailscale_ssh' | 'sftp' | 'rdp' | 'vnc'
  username?: string
  domain?: string
  port: number
  auth_type: 'tailscale_ssh' | 'password' | 'key_file' | 'managed_key' | 'key_content' | 'host_ref' | 'none'
  host_ref_id?: string
  ssh_key_ref_id?: string
  open_mode: 'embedded' | 'native'
  use_tmux: boolean
  tmux_session_name?: string
  read_only: boolean
  save_credential: boolean
  has_saved_secret: boolean
  credential_sealed: boolean
  preferences?: Record<string, unknown>
  version: number
  created_at?: string
  updated_at?: string
}

export interface DeviceView {
  id: string
  identity: DeviceIdentity
  display_name: string
  host_name: string
  alias?: string
  dns_name?: string
  os?: string
  ips: string[]
  primary_ip?: string
  routes?: string[]
  tags?: string[]
  online: boolean
  active: boolean
  direct: boolean
  relay?: string
  is_self?: boolean
  in_current_scope: boolean
  favorite: boolean
  sort_order: number
  notes?: string
  subnet_cidr?: string
  version: number
  candidate_host_id?: string
  candidate_host_name?: string
  recommended_desktop: 'rdp' | 'vnc'
  recommended_terminal: 'tailscale_ssh' | 'ssh'
  group_ids?: string[]
  profiles?: ConnectionProfile[]
  default_profiles?: Record<string, string>
  saved: boolean
  exec_source_label: string
  relay_authorized: boolean
  available_actions: string[]
}

export interface NetworkSnapshot {
  enabled: boolean
  connected: boolean
  backend_state: string
  where: string
  remote: boolean
  exec_host_id?: string
  control_url: string
  network_id: string
  account_scope: string
  source_node_name?: string
  source_user?: string
  self_ips?: string[]
  authorized_routes?: string[]
}

export interface DeviceGroup {
  id: string
  kind: 'device' | 'command'
  name: string
  sort_order: number
  version: number
}

export interface GroupMember {
  id: string
  group_id: string
  item_type: 'device' | 'command'
  item_id: string
  sort_order: number
}

export interface CommandPlaceholder {
  key: string
  label: string
  default_value?: string
  secret?: boolean
}

export interface QuickCommand {
  id: string
  builtin_key?: string
  name: string
  group_name: string
  template: string
  description?: string
  os_filter?: string
  favorite: boolean
  sort_order: number
  read_only: boolean
  sensitive: boolean
  placeholders?: CommandPlaceholder[]
  version: number
}

export interface RouteSnapshot {
  exec_mode: string
  exec_host_id?: string
  exec_label: string
  target_addr: string
  target_port: number
  source_node_name?: string
  source_user?: string
  via_relay: boolean
}

export interface PreparedConnection {
  prepare_id: string
  device_id: string
  device_name: string
  target_kind: 'node' | 'subnet'
  target_key: string
  profile_id?: string
  purpose: 'terminal' | 'desktop' | 'files'
  protocol: 'ssh' | 'tailscale_ssh' | 'sftp' | 'rdp' | 'vnc'
  open_mode: 'embedded' | 'native'
  username: string
  domain?: string
  port: number
  auth_type: string
  host_ref_id?: string
  ssh_key_ref_id?: string
  local_key_path?: string
  use_tmux: boolean
  tmux_session_name?: string
  read_only: boolean
  route: RouteSnapshot
  route_display: string
  expected_host_key?: string
  host_key_verified: boolean
  required_fields: string[]
  warnings?: string[]
  can_one_click_connect: boolean
  allow_save_credential: boolean
  expires_at: string
}

export interface RemoteSession {
  id: string
  device_id: string
  device_name: string
  profile_id?: string
  title: string
  purpose: 'terminal' | 'desktop' | 'files'
  protocol: 'ssh' | 'tailscale_ssh' | 'sftp' | 'rdp' | 'vnc'
  open_mode: 'embedded' | 'native'
  username?: string
  route: RouteSnapshot
  state: 'preparing' | 'pending_confirm' | 'connecting' | 'connected' | 'resumable' | 'ended' | 'failed'
  read_only: boolean
  use_tmux: boolean
  tmux_session?: string
  check_url?: string
  created_at: string
  connected_at?: string
  detached_at?: string
  resume_deadline?: string
  ended_at?: string
  termination_reason?: string
  last_seq: number
  local_forward_addr?: string
  native_launch_pending?: boolean
}

export interface ProbeResult {
  device_id: string
  protocol: string
  target_addr: string
  port: number
  node_online: boolean
  reachable: boolean
  latency_ms: number
  status: string
  banner?: string
  hint?: string
  error_category?: string
  probed_at: string
  cached: boolean
}

export interface NativeLaunchDescriptor {
  session_id: string
  protocol: 'rdp' | 'vnc'
  available: boolean
  connect_host?: string
  connect_port?: number
  launch_uri?: string
  download_file_name?: string
  download_content?: string
  local_forward_addr?: string
  recommend_embedded?: boolean
  status_note: string
}

export interface SFTPEntry {
  name: string
  path: string
  size: number
  mode: string
  perm: string
  mod_time: string
  is_dir: boolean
  is_symlink: boolean
  type: 'dir' | 'file' | 'symlink'
}

export interface SFTPListResult {
  path: string
  parent: string
  home: string
  entries: SFTPEntry[]
}

export interface SFTPReadResult {
  path: string
  name: string
  size: number
  mode: string
  perm: string
  mod_time: string
  version: string
  content: string
}

export interface HistoryEntry {
  session_id: string
  device_id: string
  device_name: string
  protocol: string
  purpose: string
  username?: string
  source_path: string
  started_at: string
  ended_at?: string
  duration_sec: number
  result: string
  error_category?: string
}

export interface RelayGrant {
  target_key: string
  protocols: string[]
}

export interface QuotaPolicy {
  max_terminals: number
  max_desktops: number
  max_transfers: number
  terminal_scrollback_lines: number
  terminal_buffer_max_bytes: number
  terminal_detach_minutes: number
  desktop_detach_seconds: number
  probe_cache_seconds: number
  history_retention_days: number
}

export interface AccessPolicy {
  relay_enabled: boolean
  allow_save_credentials: boolean
  allow_auto_clipboard: boolean
  allow_microphone: boolean
  allow_file_transfer: boolean
  allow_audio_output: boolean
  relay_grants: RelayGrant[]
  quotas: QuotaPolicy
  policy_version: number
  updated_at?: string
}

export interface TrustRecord {
  id: string
  device_id: string
  scope_key: string
  protocol: string
  endpoint: string
  fingerprint: string
  local_key_path_override?: string
  verified_at: string
  updated_at: string
}

export interface GatewayConfig {
  id: string
  name: string
  kind: 'existing' | 'docker' | 'local' | 'remote'
  addr: string
  host_id?: string
  managed: boolean
  version?: string
  container_name?: string
  idle_stop_minutes: number
  allow_virtual_drive: boolean
  tls_pin?: string
  enabled: boolean
}

export interface EnvironmentStatus {
  os: string
  server_profile: boolean
  local_install_allowed: boolean
  local_services_allowed: boolean
  tailscale: { installed: boolean; running: boolean; reachable: boolean; version?: string; message?: string }
  docker: { installed: boolean; running: boolean; reachable: boolean; version?: string; message?: string }
  guacd: { installed: boolean; running: boolean; reachable: boolean; version?: string; message?: string }
  native_clients: Record<string, string>
  protocols: Record<string, { embedded_available: boolean; native_available: string; notes?: string }>
  gateways: {
    config: GatewayConfig
    reachable: boolean
    running: boolean
    version?: string
    capabilities?: string
    route_verified?: boolean
    message?: string
    active_desktops: number
  }[]
  quotas: {
    used_terminals: number
    max_terminals: number
    used_desktops: number
    max_desktops: number
    used_transfers: number
    max_transfers: number
  }
}

export interface GatewayTaskState {
  id: string
  gateway_id: string
  action: string
  status: 'running' | 'success' | 'error' | 'cancelled'
  step: string
  logs: string[]
  error?: string
  started_at: string
  finished_at?: string
}

export interface DriveEntry {
  name: string
  size: number
  mod_time: string
  is_dir: boolean
}

export interface TerminalPreferences {
  fontFamily: string
  fontSize: number
  lineHeight: number
  theme: 'auto' | 'dark' | 'light' | 'nord' | 'monokai'
  cursorStyle: 'block' | 'underline' | 'bar'
  copyOnSelect: boolean
  rightClickPaste: boolean
  scrollback: number
  keepaliveSeconds: number
  defaultTmux: boolean
}

export const DEFAULT_TERMINAL_PREFS: TerminalPreferences = {
  fontFamily: '"JetBrains Mono", "SF Mono", Menlo, monospace',
  fontSize: 13,
  lineHeight: 1.25,
  theme: 'auto',
  cursorStyle: 'block',
  copyOnSelect: true,
  rightClickPaste: false,
  scrollback: 5000,
  keepaliveSeconds: 25,
  defaultTmux: false,
}

export interface DesktopPreferences {
  defaultProtocol: 'auto' | 'rdp' | 'vnc'
  quality: 'smooth' | 'balanced' | 'hd'
  resolution: 'auto' | '1280x800' | '1920x1080' | '2560x1440'
  scaleMode: 'fit' | 'original'
  defaultFullscreen: boolean
  soundEnabled: boolean
  clipboardMode: 'manual' | 'auto'
  defaultOpenMode: 'embedded' | 'native'
  touchMode: 'direct' | 'trackpad'
}

export const DEFAULT_DESKTOP_PREFS: DesktopPreferences = {
  defaultProtocol: 'auto',
  quality: 'balanced',
  resolution: 'auto',
  scaleMode: 'fit',
  defaultFullscreen: false,
  soundEnabled: true,
  clipboardMode: 'manual',
  defaultOpenMode: 'embedded',
  touchMode: 'direct',
}
