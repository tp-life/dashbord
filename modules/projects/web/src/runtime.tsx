import type { RouteTarget } from '@workbench/sdk'
import { shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The 项目 (projects) module's view of the shell (module contract v2,
 * docs/plans/shell-convergence.md C4): shell services come from @workbench/shell / @workbench/ui
 * under the names the module's code uses. 部署 / 本机服务 / 素材 / frp pieces live in ./integrations.
 */

export {
  COPY_FAILED,
  Card,
  Dialog,
  EmptyState,
  Field,
  Notice,
  Page,
  PageHeader,
  Pill,
  RowMenu,
  SearchField,
  Segmented,
  SettingRow,
  Switch,
  Tag,
  Toolbar,
  copyText,
  formatBytes,
} from '@workbench/ui'
export {
  ModuleFooterSettings,
  ShellLayout,
  ShellSidebarNav as SidebarNav,
  ShellSlotActionBar as SlotActionBar,
  chooseDirectory,
  emitSettingsChanged,
  moduleSettingsTab,
  openLink,
  openRefEvent,
  openTaskEvent,
  readHash,
  startPolling,
  streamSSE,
  useCapability,
  useFeatures,
  useLiveEvent,
  useModuleLabel,
  useRegisterShellCommands as useRegisterCommands,
  useSettingsChanged,
  useShellChrome as useShell,
  writeHash,
  type ShellCommand as CommandItem,
  type SidebarNavItem as NavItem,
} from '@workbench/shell'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}

/** Capabilities the module checks (host feature probes). */
export const CAP = {
  projectScripts: 'projects.scripts',
  localServices: 'local.services',
  localBuild: 'local.build',
  fileBrowser: 'local.file_browser',
} as const

/** The 项目 tab of a 部署 page ("#deploy/projects" → "services"; 部署 and 本机服务 are merged into 项目). */
export function deployTabKey(tab: string): string {
  return tab === 'projects' ? 'services' : tab || 'overview'
}

/** The 项目 tab of a 本机服务 page ("#local/services" → "local-services"). */
export function localTabKey(tab: string): string {
  return tab === 'services' || tab === 'settings' ? 'local-' + tab : 'local'
}

// ---------------------------------------------------------------- shared shapes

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

