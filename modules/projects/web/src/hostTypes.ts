import type { RouteTarget } from '@workbench/sdk'

// Shapes 项目 shares with 部署 / 本机服务 (copied from the flagship's web/src/types.ts).

export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'neutral'


export interface ArtifactMapping {
  source: string
  target: string
  executable: boolean
}

export interface DockerConfig {
  deploy_mode: string
  image: string
  dockerfile: string
  compose_file: string
  container_name: string
  ports: string[]
  volumes: string[]
  network: string
  restart_policy: string
  command: string
  extra_args: string
  pull_always: boolean
  build_args: Array<{ key: string; value: string }>
}

export interface Project {
  id: string
  name: string
  slug: string
  service_type: string
  description: string
  local_dir: string
  build_command: string
  artifact_mappings: ArtifactMapping[]
  ignore_patterns: string[]
  shared_paths?: Array<{ path: string; mode: string }>
  default_remote_dir: string
  default_exec_start: string
  post_extract_cmd: string
  keep_releases: number
  default_env_vars: Array<{ key: string; value: string }>
  default_docker_config: DockerConfig
  created_at: string
  updated_at: string
  kind?: string
  repo_remote?: string
  github_repo?: string
  default_branch?: string
  git_account_id?: string
  tags?: string[]
  note_id?: string
  archived?: boolean
  pinned?: boolean
  links?: Array<{ label: string; url: string }>
  git?: any
}

export interface Deployment {
  id: string
  project_id: string
  host_id: string
  instance_name: string
  remote_dir: string
  process_mode: string
  service_name: string
  exec_start: string
  run_user: string
  auto_start: boolean
  runtime_status?: string
  last_status_msg?: string
  current_release?: string
  last_deployed_at?: string
  caddy_enabled?: boolean
  caddy_config?: any
  [key: string]: any
}

export interface LiveTask {
  id: string
  kind: string
  module: string
  title: string
  status: string
  stage?: string
  message?: string
  link?: RouteTarget
  started_at: string
  finished_at?: string
}

