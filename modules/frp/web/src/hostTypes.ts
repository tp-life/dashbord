// Types shared with the host shell (copied from the flagship web/src/types.ts and shell).

export interface ComponentStatus {
  installed: boolean
  running: boolean
  managed?: boolean
  version?: string
  summary?: string
}

export interface Host {
  id: string
  name: string
  group_name: string
  host: string
  port: number
  username: string
  auth_type: 'password' | 'key_file' | 'key_content' | 'managed_key'
  key_path: string
  ssh_key_id?: string
  ssh_key_name?: string
  local_key_path?: string
  key_file_missing?: boolean
  use_ssh_pass_for_sudo: boolean
  jump_host_id: string
  via_proxy?: boolean
  jump_host_name?: string
  host_key_fp?: string
  has_password: boolean
  has_key_content: boolean
  has_sudo_password: boolean
  os_info: string
  /** debian | rhel | arch | suse | alpine | linux | darwin; '' until first successful probe */
  os_family?: string
  arch: string
  last_boot_time: string
  previous_boot_time: string
  rebooted_recently: boolean
  uptime_text: string
  cpu_usage: number
  mem_usage: number
  disk_usage: number
  installed_tools: InstalledTools
  components?: HostComponents
  /** The host's own Tailscale addresses, from the last probe or tailnet join. */
  tailscale_ips?: string[]
  status: 'online' | 'offline' | 'unknown'
  last_error: string
  last_checked_at?: string
  created_at: string
  updated_at: string
}

export interface HostComponents {
  tailscale: ComponentStatus
  headscale: ComponentStatus
  frps: ComponentStatus
  frpc: ComponentStatus
  proxynode: ComponentStatus
}

export interface InitLogEntry {
  timestamp: string
  message: string
}

export interface InitTask {
  id: string
  host_id: string
  host_name: string
  host_addr: string
  script_ids: string[]
  script_names: string[]
  status: 'running' | 'success' | 'error' | 'cancelled'
  error?: string
  log_count: number
  logs?: InitLogEntry[]
  started_at: string
  finished_at?: string
}

export interface InstalledTools {
  caddy: boolean
  docker: boolean
  node: boolean
  python: boolean
  uv: boolean
  rsync: boolean
  nginx: boolean
  tailscale?: boolean
}

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'neutral'
