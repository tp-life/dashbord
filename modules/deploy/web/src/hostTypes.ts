/** 部署页面使用的宿主消息和本模块数据投影。 */

export interface Artifact {
  build_digest?: string
  protection?: string
  references?: number
  id: string
  project_id: string
  version: string
  arch: string
  source_type: 'build' | 'upload'
  file_path: string
  size_bytes: number
  sha256: string
  manifest: Record<string, string>
  git_commit: string
  notes: string
  pinned: boolean
  created_at: string
}

export interface ArtifactMapping {
  source: string
  target: string
  executable: boolean
}

export interface CaddyConfig {
  mode: 'domain' | 'domain_http' | 'domain_custom_https' | 'port' | 'internal_tls'
  listen_addr: string
  enable_gzip?: boolean
  serve_static: boolean
  static_root?: string
  static_sub: string
  static_prefix?: string
  spa_fallback: boolean
  browse_files?: boolean
  upstreams: CaddyUpstream[]
  max_body_size?: string
  enable_cors?: boolean
  enable_access_log?: boolean
  basic_auth_user?: string
  basic_auth_pass?: string
  custom_headers?: CaddyHeader[]
  extra_directives?: string
  use_raw: boolean
  raw_snippet: string
}

export interface CaddyHeader {
  key: string
  value: string
}

export interface CaddyUpstream {
  path: string
  target: string
  strip_prefix: boolean
  websocket?: boolean
}

export interface CloudflareConfig {
  configured: boolean
  token_masked: string
  default_zone_id: string
  default_zone_name: string
  default_proxied: boolean
}

export interface CloudflareDNSRecord {
  id: string
  zone_id: string
  zone_name: string
  name: string
  type: string
  content: string
  proxied: boolean
  proxiable: boolean
  ttl: number
  comment?: string
  modified_on?: string
}

export interface CloudflareUpsertResult {
  action: 'created' | 'updated'
  zone: CloudflareZone
  record: CloudflareDNSRecord
}

export interface CloudflareZone {
  id: string
  name: string
  status: string
}

export type { ShellCommand as CommandItem } from '@workbench/shell'

export interface ComponentItem extends ComponentStatus {
  name: HostExtensionKey
  label: string
  description: string
  connector: string
  service_name: string
  config_path: string
  supported: boolean
}

export interface ComponentStatus {
  installed: boolean
  running: boolean
  managed?: boolean
  version?: string
  summary?: string
}

export interface ConfigFile {
  path: string
  content: string
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
export interface ConfirmState {
  title: string
  description: string
  impactItems?: string[]
  impactTitle?: string
  options?: { id: string; label: string; hint?: string; defaultChecked?: boolean; danger?: boolean }[]
  confirmLabel?: string
  danger?: boolean
  scene?: string
  onConfirm: (checked: Record<string, boolean>) => Promise<void> | void
  onCancel?: () => void
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
export type DeployHostRequest =
  | { kind: 'create'; input: Partial<HostInput> }
  /** Filters the host list by query, or (hostId) scrolls to and highlights that host. */
  | { kind: 'show'; query: string; hostId?: string }
  /** Opens the frps / frpc install dialog for a host (from 组网 · frp). */
  | { kind: 'frp'; mode: 'frps' | 'frpc'; hostId: string; from?: UiLink }

export interface DeployInstanceState {
  status: 'queued' | 'running' | 'success' | 'failed' | 'skipped' | string
  message?: string
}

export interface DeployLogEntry {
  timestamp: string
  deployment_id?: string
  instance?: string
  stage: string
  message: string
}

/** 当前设备的交付任务状态。只读回执没有日志或可操作的运行现场，未知结果不能视作失败后重试。 */
export interface DeployTask {
  receipt_only?: boolean
  /** 仅本机回执提供，外层按批次，内层按确认页的位置排序。旧版不含此字段。 */
  batch_progress?: string[][]
  id: string
  kind: 'single' | 'batch'
  project_id: string
  project_name: string
  deployment_id?: string
  deployment_ids?: string[]
  title: string
  action: 'deploy' | 'rollback' | 'config_sync' | string
  status: 'running' | 'success' | 'error' | 'cancelled' | 'unverified'
  summary?: string
  error?: string
  instance_status?: Record<string, DeployInstanceState>
  log_count: number
  logs?: DeployLogEntry[]
  started_at: string
  finished_at?: string
}

export interface Deployment {
  /** 概览中当前主机及跳板的只读路径摘要，缺失时不能从页面发起远端取证。 */
  route_key?: string
  /** 只读的本机登记进度，未返回该字段的旧服务端沿用原有成功提示。 */
  sync_pending?: boolean
  id: string
  project_id: string
  host_id: string
  /** 环境缺失时保留引用，页面始终按人工确认展示，不能根据主机或名称推断。 */
  environment_id?: string
  environment_name?: string
  environment_risk?: string
  instance_name: string
  project_name?: string
  project_slug?: string
  project_service_type?: string
  /** 当前设备缺少原机器档案，保留标识和历史，等待原目标恢复。 */
  host_missing?: boolean
  host_name?: string
  host_address?: string
  host_status?: string
  host_rebooted?: boolean
  remote_dir: string
  process_mode: 'process' | 'systemd' | 'static' | 'docker' | 'legacy'
  local_service_id?: string
  service_name: string
  exec_start: string
  run_user: string
  auto_start: boolean
  env_vars: EnvVar[]
  config_files: ConfigFile[]
  shared_dirs?: string[]
  shared_paths?: SharedPathRule[]
  docker_config: DockerConfig
  legacy_check_cmd: string
  legacy_start_cmd: string
  legacy_stop_cmd: string
  legacy_log_path: string
  health_check_type: 'none' | 'tcp' | 'http'
  health_check_target: string
  health_check_timeout: number
  caddy_enabled: boolean
  caddy_config: CaddyConfig
  current_release: string
  current_artifact_sha256?: string
  runtime_status: 'running' | 'stopped' | 'failed' | 'unknown'
  last_status_msg: string
  last_deployed_at?: string
  created_at: string
  updated_at: string
}

export interface DockerConfig {
  deploy_mode: 'image' | 'dockerfile' | 'compose' | ''
  image: string
  dockerfile: string
  compose_file: string
  container_name: string
  ports: string[]
  volumes: string[]
  network: string
  restart_policy: 'unless-stopped' | 'always' | 'on-failure' | 'no' | string
  command: string
  extra_args: string
  pull_always: boolean
  build_args: EnvVar[]
}

export interface EnvVar {
  key: string
  value: string
}

export interface FSEntry {
  name: string
  path: string
  is_dir: boolean
  size: number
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
  /** 跳板无法完整解析时只允许修复，不能用部分链路连接。 */
  jump_unavailable?: boolean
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

export interface HostActionsPrefs {
  extensions: Record<HostExtensionKey, HostExtensionVisibilityMode>
  extension_order: HostExtensionKey[]
  pinned_builtin: string[]
}

export interface HostActionsSettings {
  prefs: HostActionsPrefs
  connector_states: Record<string, boolean>
  effective_extensions: Record<HostExtensionKey, boolean>
}

export interface HostComponents {
  tailscale: ComponentStatus
  headscale: ComponentStatus
  frps: ComponentStatus
  frpc: ComponentStatus
  proxynode: ComponentStatus
}

export type HostExtensionKey = 'tailscale' | 'headscale' | 'frps' | 'frpc' | 'proxynode'

export type HostExtensionVisibilityMode = 'auto' | 'show' | 'hide'

export interface HostInput {
  name: string
  group_name: string
  host: string
  port: number
  username: string
  auth_type: 'password' | 'key_file' | 'key_content' | 'managed_key'
  password: string
  key_path: string
  ssh_key_id?: string
  local_key_path?: string
  key_content: string
  sudo_password: string
  /** Remove the saved SSH password / key passphrase (an empty field keeps it). */
  clear_password?: boolean
  clear_sudo_password?: boolean
  use_ssh_pass_for_sudo: boolean
  jump_host_id: string
  via_proxy?: boolean
}

export interface InitLogEntry {
  timestamp: string
  message: string
}

export interface InitScript {
  id: string
  name: string
  description: string
  category: 'builtin' | 'custom'
  script: string
  /** comma list of OS families the script targets; '' = any */
  platforms?: string
  pinned_to_host_menu?: boolean
  exec_mode?: 'task' | 'terminal'
  sort_order?: number
  created_at: string
  updated_at: string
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

// eslint-disable-next-line @typescript-eslint/no-explicit-any
export type LiveTask = any

// eslint-disable-next-line @typescript-eslint/no-explicit-any
export type MenuEntry = any

export type NavItem<T extends string = string> = { id: T; label: string; icon?: any; badge?: any; section?: string; [key: string]: any }

export interface OpsContainer {
  id: string
  name: string
  image: string
  state: string
  status: string
  ports: string
}

export interface OpsPort {
  proto: string
  address: string
  port: string
  process: string
  pid: string
}

export interface OpsProcess {
  pid: string
  user: string
  cpu: number
  mem: number
  rss_kb: number
  command: string
}

export interface OpsService {
  name: string
  kind: 'systemd' | 'launchd' | string
  load_state: string
  active_state: string
  sub_state: string
  description: string
}

export interface OpsSnapshot {
  meta: {
    os_family: string
    uptime: string
    load_avg: string
    has_docker: boolean
    has_systemd: boolean
    has_launchd: boolean
    sudo_used: boolean
    collected_at: string
  }
  ports: OpsPort[]
  processes: OpsProcess[]
  containers: OpsContainer[]
  services: OpsService[]
}

/** 仅当前进程的证据，运行检查与主动探活独立过期。缺项表示无法核实。 */
export interface RuntimeSignal {
  checked_at?: string
  reachable: boolean
  status?: Deployment['runtime_status']
  pointer?: 'matched' | 'drift'
  health?: 'disabled' | 'invalid' | 'passed' | 'failed' | 'unknown'
  health_at?: string
  failed: number
  unverified: number
}

/** 本机限时许可的显示投影。任何字段都不能用作执行授权，确认号只在专用对话框读取。 */
export interface RecoveryPermit {
  state: string
  expires: string
  pause_until: string
  retry_after: string
  attempts: number
  failures: number
}

export interface OverviewData {
  recovery?: Record<string, RecoveryPermit>
  sampled_at?: string
  signals?: Record<string, RuntimeSignal> | null
  hosts: Host[]
  deployments: Deployment[]
  projects_count: number
  hosts_count: number
  online_hosts: number
  rebooted_hosts: number
  running_deps: number
  stopped_deps: number
  /** 旧版停止数包含运行失败，新字段区分已停止、运行失败与未知。页面按实时证据计算。 */
  confirmed_stopped_deps?: number
  failed_deps?: number
  unknown_deps?: number
}

export interface Project {
  id: string
  name: string
  slug: string
  service_type: 'binary' | 'frontend' | 'script' | 'docker' | 'legacy'
  description: string
  local_dir: string
  build_command: string
  artifact_mappings: ArtifactMapping[]
  ignore_patterns: string[]
  shared_paths?: SharedPathRule[]
  default_remote_dir: string
  default_exec_start: string
  post_extract_cmd: string
  keep_releases: number
  default_env_vars: EnvVar[]
  default_docker_config: DockerConfig
  created_at: string
  updated_at: string
}

/** 本机发布流水。待核实表示目标可能已变更，需要结合实际指向和日志判断，不能直接重发。 */
export interface Release {
  recovery?: import('./releaseRecovery').ReleaseRecovery
  id: string
  deployment_id: string
  artifact_id: string
  version: string
  action: 'deploy' | 'rollback' | 'config_sync'
  status: 'running' | 'success' | 'failed' | 'unverified'
  log_output: string
  started_at: string
  finished_at?: string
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
  content: string
}

export interface SSHKey {
  id: string
  name: string
  fingerprint: string
  has_private_key: boolean
  has_passphrase: boolean
  created_at: string
  updated_at: string
}

export interface SharedDiffResult {
  path: string
  mode: SharedPathMode
  local_exists: boolean
  remote_exists: boolean
  has_backup: boolean
  is_binary: boolean
  local_content: string
  remote_content: string
  local_sha256: string
  remote_sha256: string
  remote_path: string
}

export type SharedPathMode = 'seed_once' | 'protected_config'

export interface SharedPathRule {
  path: string
  mode: SharedPathMode
}

export interface SharedPathStatusItem {
  path: string
  mode: SharedPathMode
  from_project: boolean
  from_deployment: boolean
  initialized: boolean
  is_dir: boolean
  has_backup: boolean
  local_exists: boolean
  local_is_dir: boolean
  local_size: number
  local_sha256?: string
  remote_size: number
  remote_sha256?: string
  status: 'uninitialized' | 'synced' | 'modified' | 'remote_only' | 'initialized_dir'
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
export type UiLink = any
