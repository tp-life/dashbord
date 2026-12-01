import type { EnvVar } from '../../types'

export type LocalKind = 'systemd' | 'launchd' | 'brew' | 'docker' | 'process' | 'attach'
export type LocalState = 'running' | 'stopped' | 'failed' | 'starting' | 'stopping' | 'not-found' | 'unknown'
export type LocalAction = 'start' | 'stop' | 'restart' | 'enable' | 'disable'

export interface LocalMatchRule {
  pid?: number
  name?: string
  cmdline_regex?: string
  port?: number
}

export interface LocalServiceSpec {
  command?: string
  args?: string[]
  cwd?: string
  restart?: '' | 'never' | 'on-failure' | 'always'
  autostart?: boolean
  /** Build before 重新构建并重启 (process), e.g. "make build". */
  build?: string
  match?: LocalMatchRule
  log_path?: string
  engine?: string
}

export interface LocalService {
  id: string
  name: string
  group_name: string
  kind: LocalKind
  ref: string
  scope: '' | 'system' | 'user'
  spec: LocalServiceSpec
  env_vars: EnvVar[]
  config_paths: string[]
  notes: string
  /** Project the service was started from (项目 › 本机运行). */
  project_id?: string
  sort_order: number
  created_at: string
  updated_at: string
}

export interface LocalStatus {
  state: LocalState
  sub_state?: string
  main_pid?: number
  pids?: number[]
  since?: string
  enabled?: string
  exit_code?: number
  detail?: string
  error?: string
}

export interface LocalUsage {
  cpu: number
  rss: number
  mem_pct: number
  procs: number
  threads: number
  ports: number[]
}

export interface LocalSnapshot extends LocalService {
  status: LocalStatus
  usage: LocalUsage
  checked_at: string
}

export interface LocalCandidate {
  kind: LocalKind
  ref: string
  scope?: 'system' | 'user'
  name: string
  description?: string
  state?: LocalState
  enabled?: string
  pid?: number
  engine?: string
  match?: LocalMatchRule
  config_paths?: string[]
  managed_id?: string
  /** Running-process candidates (attach): aggregated over processes sharing the name. */
  procs?: number
  rss?: number
  user?: string
  ports?: number[]
}

export interface DiscoverResponse {
  candidates: LocalCandidate[]
  errors: Record<string, string>
}

export interface HostInfo {
  hostname: string
  os: string
  platform: string
  kernel: string
  arch: string
  uptime: number
  cpus: number
  cpu: number
  load1: number
  load5: number
  load15: number
  mem_total: number
  mem_used: number
  mem_pct: number
  disk_total: number
  disk_used: number
  disk_pct: number
}

export interface LocalOverview {
  host: HostInfo
  counts: { total: number; running?: number; stopped?: number; abnormal?: number }
  services: LocalSnapshot[]
}

export interface LocalCapabilities {
  os: string
  arch: string
  providers: { kind: LocalKind; available: boolean }[]
  sudo: { root: boolean; passwordless: boolean; stored_password: boolean }
}

export interface LocalProcInfo {
  pid: number
  ppid: number
  name: string
  cmdline: string
  user: string
  status: string
  cpu: number
  rss: number
  threads: number
  fds: number
  started: string
  ports: number[]
  children?: number[]
}

export interface MetricPoint {
  t: number
  cpu: number
  rss: number
}

export interface LocalConfigFile {
  path: string
  source: 'auto' | 'detected' | 'user'
  /** Detection evidence: open file handle, command line argument, environment, EnvironmentFile, docker bind mount, program default. */
  via?: 'open' | 'args' | 'env' | 'env-file' | 'mount' | 'default'
  reason?: string
  in_use: boolean
  exists: boolean
  size: number
  mtime: string
  content?: string
  writable: boolean
  need_sudo: boolean
}

export interface LocalSettings {
  has_sudo_password: boolean
  sample_seconds: number
}

export interface HealthItem {
  level: 'ok' | 'info' | 'warn' | 'error'
  text: string
}

export interface ServiceAbout {
  summary: string
  description?: string
  homepage?: string
  docs?: string[]
  binary?: string
  package?: { manager: string; name: string; version?: string; description?: string; url?: string }
  project?: { dir: string; name?: string; version?: string; readme?: string }
  facts: { label: string; value: string; mono?: boolean }[]
  health: HealthItem[]
  issues: { level: 'warn' | 'error'; time?: string; text: string }[]
  issues_source?: string
  checked_at: string
}
