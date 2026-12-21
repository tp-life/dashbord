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

export interface ComponentStatus {
  installed: boolean
  running: boolean
  managed?: boolean
  version?: string
  summary?: string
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

export interface ComponentItem extends ComponentStatus {
  name: HostExtensionKey
  label: string
  description: string
  connector: string
  service_name: string
  config_path: string
  supported: boolean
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

export interface OpsContainer {
  id: string
  name: string
  image: string
  state: string
  status: string
  ports: string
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

export interface SSHKey {
  id: string
  name: string
  fingerprint: string
  has_private_key: boolean
  has_passphrase: boolean
  created_at: string
  updated_at: string
}

export interface SyncModuleMeta {
  id: string
  title: string
  order: number
  priority?: number
  default_enabled?: boolean
  per_machine?: boolean
  blob_channel?: boolean
}

export interface SyncModules {
  notes: boolean
  schedule: boolean
  projects: boolean
  rss: boolean
  market: boolean
  hosts: boolean
  proxyd: boolean
  tailscale: boolean
  frp?: boolean
  plugins: boolean
  module_data?: boolean
  preferences: boolean
  warnings?: boolean
  hot?: boolean
  practice?: boolean
  codelab?: boolean
  devtools?: boolean
  github?: boolean
  connectors?: boolean
  collect?: boolean
  assets?: boolean
  books?: boolean
  [key: string]: boolean | undefined
}

export interface SyncSettings {
  enabled: boolean
  device_id: string
  device_name: string
  provider: 'r2' | 's3' | 'cos' | 'oss' | 'minio' | 'custom' | string
  endpoint: string
  region: string
  bucket: string
  prefix: string
  access_key: string
  secret_key?: string
  has_secret: boolean
  path_style: boolean
  passphrase?: string
  has_passphrase: boolean
  key_epoch: number
  interval_minutes: number
  modules: SyncModules
  sync_credentials: boolean
  proxyd_apply_mode: 'preview' | 'auto'
  quota_mb: number
  log_retention_days: number
  snapshot_daily_keep: number
  snapshot_weekly_keep: number
  max_device_backups: number
  auto_backup_enabled: boolean
}

export interface SyncUsageReport {
  total_bytes: number
  quota_bytes: number
  percent: number
  warning: boolean
  quota_blocked: boolean
  object_count: number
  by_module: Record<string, number>
  by_backup: Record<string, number>
  updated_at?: string
}

export interface ModuleSyncStatus {
  module: string
  enabled: boolean
  pending_count: number
  last_sync_at?: string
  last_error?: string
  pulled: number
  pushed: number
}

export interface SyncStatus {
  configured: boolean
  enabled: boolean
  running: boolean
  device_id: string
  device_name: string
  last_sync_at?: string
  last_error?: string
  key_epoch: number
  open_conflicts: number
  usage: SyncUsageReport
  modules: ModuleSyncStatus[]
}

export interface SyncConflict {
  id: string
  module: string
  entity_type: string
  entity_id: string
  copy_id?: string
  kind?: 'note_copy' | 'edit_conflict' | 'delete_vs_edit' | 'field_conflict' | 'proxyd_pending' | string
  winner?: 'local' | 'remote' | 'merged' | 'pending' | string
  summary: string
  local_hlc?: string
  remote_hlc?: string
  local_at?: string
  remote_at?: string
  remote_device_name?: string
  local_deleted?: boolean
  remote_deleted?: boolean
  local_preview?: Record<string, unknown> | null
  remote_preview?: Record<string, unknown> | null
  current_preview?: Record<string, unknown> | null
  can_resolve?: boolean
  resolved: boolean
  resolution?: string
  resolved_at?: string
  created_at: string
}

export interface SyncSnapshotInfo {
  key: string
  module: string
  device_id: string
  size: number
  created_at: string
}

export interface SyncBackupInfo {
  key: string
  device_id: string
  device_name?: string
  size: number
  created_at: string
  modules?: string[]
  include_credentials?: boolean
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

export interface ArtifactMapping {
  source: string
  target: string
  executable: boolean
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

export interface Artifact {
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

export interface EnvVar {
  key: string
  value: string
}

export interface ConfigFile {
  path: string
  content: string
}

export interface CaddyUpstream {
  path: string
  target: string
  strip_prefix: boolean
  websocket?: boolean
}

export interface CaddyHeader {
  key: string
  value: string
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

export const LOCAL_HOST_ID = '__local__'

export function isLocalHost(hostId?: string | null): boolean {
  return hostId === LOCAL_HOST_ID
}

export interface Deployment {
  id: string
  project_id: string
  host_id: string
  instance_name: string
  project_name?: string
  project_slug?: string
  project_service_type?: string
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
  runtime_status: 'running' | 'stopped' | 'failed' | 'unknown'
  last_status_msg: string
  last_deployed_at?: string
  created_at: string
  updated_at: string
}

export interface Release {
  id: string
  deployment_id: string
  artifact_id: string
  version: string
  action: 'deploy' | 'rollback' | 'config_sync'
  status: 'running' | 'success' | 'failed'
  log_output: string
  started_at: string
  finished_at?: string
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

export interface OverviewData {
  hosts: Host[]
  deployments: Deployment[]
  projects_count: number
  hosts_count: number
  online_hosts: number
  rebooted_hosts: number
  running_deps: number
  stopped_deps: number
}

export interface FSEntry {
  name: string
  path: string
  is_dir: boolean
  size: number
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

export interface CloudflareConfig {
  configured: boolean
  token_masked: string
  default_zone_id: string
  default_zone_name: string
  default_proxied: boolean
}

export interface CloudflareZone {
  id: string
  name: string
  status: string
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

export interface DeployLogEntry {
  timestamp: string
  deployment_id?: string
  instance?: string
  stage: string
  message: string
}

export interface DeployInstanceState {
  status: 'queued' | 'running' | 'success' | 'failed' | 'skipped' | string
  message?: string
}

export interface DeployTask {
  id: string
  kind: 'single' | 'batch'
  project_id: string
  project_name: string
  deployment_id?: string
  deployment_ids?: string[]
  title: string
  action: 'deploy' | 'rollback' | 'config_sync' | string
  status: 'running' | 'success' | 'error' | 'cancelled'
  summary?: string
  error?: string
  instance_status?: Record<string, DeployInstanceState>
  log_count: number
  logs?: DeployLogEntry[]
  started_at: string
  finished_at?: string
}

export interface AuthStatus {
  app_id?: string
  app_name?: string
  auth_required: boolean
  authenticated: boolean
  password_enabled: boolean
  env_token_enabled: boolean
  auto_inspect_minutes: number
  /** 项目 module: minutes between background git status checks of local repositories (0 = off). */
  repo_refresh_minutes?: number
  /** Server profile without a password yet: log in with the setup token printed in the server log. */
  setup_required?: boolean
  /** The password cannot be cleared (server profile / non-loopback listen without DASHBORD_TOKEN). */
  password_mandatory?: boolean
}
