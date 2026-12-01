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

export interface Host {
  id: string
  name: string
  group_name: string
  host: string
  port: number
  username: string
  auth_type: 'password' | 'key_file' | 'key_content'
  key_path: string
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
  auth_type: 'password' | 'key_file' | 'key_content'
  password: string
  key_path: string
  key_content: string
  sudo_password: string
  /** Remove the saved SSH password / key passphrase (an empty field keeps it). */
  clear_password?: boolean
  clear_sudo_password?: boolean
  use_ssh_pass_for_sudo: boolean
  jump_host_id: string
  via_proxy?: boolean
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
  static_sub: string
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
  process_mode: 'systemd' | 'static' | 'docker' | 'legacy'
  service_name: string
  exec_start: string
  run_user: string
  auto_start: boolean
  env_vars: EnvVar[]
  config_files: ConfigFile[]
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
  auth_required: boolean
  authenticated: boolean
  password_enabled: boolean
  env_token_enabled: boolean
  auto_inspect_minutes: number
}
