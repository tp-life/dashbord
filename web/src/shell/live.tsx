import { dispatchToModule, openLink, type UiLink, type WorkspaceBlockSpec } from '@workbench/shell'
import type { HostInput } from '../types'

/*
 * The live layer (SSE, workspace summary, tasks, openLink, cross-module event queue) is the
 * kernel's (@workbench/shell services, kernel v0.4). This file forwards it and keeps the flagship's
 * own cross-module requests (部署 · 机器 / 项目) until they move to integrations (C4).
 *
 * The event names below are the kernel's under the "dashbord" key prefix (openRefEvent() etc.).
 */

export {
  LiveProvider,
  dispatchToModule,
  linkHref,
  notifyModuleMounted,
  openLink,
  openTask,
  resolveActivityLink,
  useLive,
  useLiveEvent,
  useModuleSummary,
  type ActivityItem,
  type LiveAlert as Alert,
  type ConnectorState,
  type LiveMessage,
  type LiveTask,
  type LiveMetric as Metric,
  type ModuleSummary,
  type OpenPanelRequest,
  type RuntimeState,
  type ServiceRuntime,
  type LiveTone as Tone,
  type UiLink,
  type WorkspaceLayout,
  type WorkspaceSummary,
} from '@workbench/shell'

/** A home block declared by the backend (GET /api/workspace/summary `blocks`). */
export type HomeBlockSpec = WorkspaceBlockSpec

/** Event requesting a shell-level modal (panel settings or connectors) to open directly. */
export const OPEN_PANEL_EVENT = 'dashbord:open-panel'

/** Event carrying the entity reference of an opened link: detail {module, tab, ref}. */
export const OPEN_REF_EVENT = 'dashbord:open-ref'

/** Event a module listens to in order to reopen the view of one of its tasks (e.g. a log modal). */
export const OPEN_TASK_EVENT = 'dashbord:open-task'

/** Request to the deploy module's hosts page from another module (e.g. Tailscale nodes). */
export type DeployHostRequest =
  | { kind: 'create'; input: Partial<HostInput> }
  /** Filters the host list by query, or (hostId) scrolls to and highlights that host. */
  | { kind: 'show'; query: string; hostId?: string }
  /** Opens the frps / frpc install dialog for a host (from 组网 · frp). */
  | { kind: 'frp'; mode: 'frps' | 'frpc'; hostId: string; from?: UiLink }

export const DEPLOY_HOST_EVENT = 'dashbord:deploy-host'

/** Switches to 部署 · 机器 and either opens the add-host form prefilled or filters to a host. */
export function openDeployHost(req: DeployHostRequest) {
  openLink({ module: 'deploy', tab: 'hosts' })
  dispatchToModule('deploy', DEPLOY_HOST_EVENT, req)
}

export const DEPLOY_PROJECT_EVENT = 'dashbord:deploy-project'

/** Opens 部署 · 项目 and focuses a project (or a deployment of it) from another module (e.g. 项目). */
export function openDeployProject(req: { projectId: string; tab?: 'projects' | 'deployments'; deploymentId?: string }) {
  openLink({ module: 'deploy', tab: req.tab || 'projects' })
  dispatchToModule('deploy', DEPLOY_PROJECT_EVENT, req)
}
