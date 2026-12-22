import { openLink, shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The frp module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services come from @workbench/shell / @workbench/ui under the names the module's code uses.
 * Opening a host in 部署 · 机器 is an integration (configureFrpIntegrations).
 */

export * from './hostTypes'
export {
  Card,
  EmptyState,
  ModalShell,
  Notice,
  Page,
  PageHeader,
  Pill,
  RowMenu,
  Segmented,
  StatGrid,
  StatTile,
  Switch,
  Tag,
  copyText,
  formatBytes,
  useEscape,
} from '@workbench/ui'
export { PathPickButton, openLink, startPolling, useLiveEvent, useShellChrome as useShell } from '@workbench/shell'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}

/** The host ID of this machine (frpc on 本机). */
export const LOCAL_HOST_ID = '__local__'

export function isLocalHost(hostId?: string | null): boolean {
  return hostId === LOCAL_HOST_ID
}

// ---------------------------------------------------------------- integrations

/** A request to 部署 · 机器 (show / create a host, install frps or frpc on it). */
export type FrpDeployHostRequest =
  | { kind: 'create'; input: Record<string, any> }
  | { kind: 'show'; query: string; hostId?: string }
  | { kind: 'frp'; mode: 'frps' | 'frpc'; hostId: string; from?: { module: string; tab?: string; ref?: string } }

export interface FrpIntegrations {
  openDeployHost?: (req: FrpDeployHostRequest) => void
}

const integ: FrpIntegrations = {}

export function configureFrpIntegrations(patch: FrpIntegrations) {
  Object.assign(integ, patch)
}

/** Opens 部署 · 机器 for a host request (only the hosts page without 部署). */
export function openDeployHost(req: FrpDeployHostRequest) {
  if (integ.openDeployHost) integ.openDeployHost(req)
  else openLink({ module: 'deploy', tab: 'hosts' })
}
