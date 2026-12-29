import { dispatchToModule, hostKey, openLink, shellApi, type ShellApiInit } from '@workbench/shell'
import type { DeployHostRequest } from './hostTypes'

/** 部署页面使用宿主提供的导航和交互控件。项目类型由项目所有者在保存配置时一并更新。 */
export * from './hostTypes'
export { getCaddyFileKey, getCaddyLiveUrl, isPrivateIP } from './caddy'
export {
  Card,
  Dialog,
  EXIT_MS,
  EmptyState,
  EnvVarsEditor,
  LazyMount,
  MeterStat,
  ModalShell,
  Notice,
  Page,
  PageHeader,
  Pill,
  RowMenu,
  SearchField,
  Segmented,
  StatGrid,
  StatTile,
  StatusDot,
  Switch,
  Tag,
  Toolbar,
  copyText,
  formatBytes,
  formatTime,
  useEscape,
  useFocusTrap,
  useFormGuard,
  usePresence,
} from '@workbench/ui'
export {
  AlertsBar,
  authLostEvent,
  openLink,
  openRefEvent,
  openTaskEvent,
  startPolling,
  useCapability,
  useHostInfo,
  useHostLabel,
  useLive,
  useLiveEvent,
  useModuleLabel,
  useRegisterShellCommands as useRegisterCommands,
  useSettingsChanged,
  useShellChrome as useShell,
  wsUrl,
} from '@workbench/shell'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}

/** Capabilities the module checks (host feature probes). */
export const CAP = { localServices: 'local.services' } as const

/** The host ID of this machine (deploy to / run on 本机). */
export const LOCAL_HOST_ID = '__local__'

export function isLocalHost(hostId?: string | null): boolean {
  return hostId === LOCAL_HOST_ID
}

// Window events, named at use time from the shell's prefix (flagship: "dashbord:…").
export const deployHostEvent = () => hostKey(':deploy-host')
export const deployProjectEvent = () => hostKey(':deploy-project')

/** Opens 部署 · 机器 and runs a host request there (show, create, install a component). */
export function openDeployHost(req: DeployHostRequest) {
  openLink({ module: 'deploy', tab: 'hosts' })
  dispatchToModule('deploy', deployHostEvent(), req)
}

/** Opens 部署 · 项目 and focuses a project (or a deployment of it) from another module (e.g. 项目). */
export function openDeployProject(req: { projectId: string; tab?: 'projects' | 'deployments'; deploymentId?: string }) {
  openLink({ module: 'deploy', tab: req.tab || 'projects' })
  dispatchToModule('deploy', deployProjectEvent(), req)
}
