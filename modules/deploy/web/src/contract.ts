/*
 * 部署's frontend contract (Phase 3D): capabilities other modules (项目) call instead of importing
 * deploy's code. Types only (`import type … from '@workbench-modules/deploy/contract'`); `.v1` only
 * gains optional fields.
 */

export interface DeployFrontendCapabilities {
  /**
   * Lets the user pick a directory (or a file with allow_file) on the machine dashbord runs on; null
   * when cancelled. For server-mode panels where the desktop's native picker is not available.
   */
  'deploy.pick_path.v1': { req: { initial_path?: string; allow_file?: boolean; title?: string }; res: { path: string | null } }
  /** Opens the editor for a new service (Docker image, adopted service…); the created project's id, or null. */
  'deploy.open_service_editor.v1': { req: { mode: 'create' }; res: { project_id: string | null } }
  /** Shows a machine in 项目 · 机器 (or 本机 for the local host). */
  'deploy.show_host.v1': { req: { host_id: string; name: string }; res: Record<string, never> }
  /**
   * Opens 项目 · 机器 for a host request: show a host, create one (form prefilled), or install frps /
   * frpc on a host (`from` is where to return to afterwards).
   */
  'deploy.open_hosts.v1': { req: { request: DeployHostsRequest }; res: Record<string, never> }
}

/** A request to 项目 · 机器 (deploy.open_hosts.v1). */
export type DeployHostsRequest =
  | { kind: 'create'; input: Record<string, any> }
  | { kind: 'show'; query: string; hostId?: string }
  | { kind: 'frp'; mode: 'frps' | 'frpc'; hostId: string; from?: { module: string; tab?: string; ref?: string } }
