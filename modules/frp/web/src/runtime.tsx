import { openLink, shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The frp module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services come from @workbench/shell / @workbench/ui under the names the module's code uses.
 * Opening a host in 项目 · 机器 goes through 部署's deploy.open_hosts.v1.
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

/** 接收 req（FrpDeployHostRequest）并打开机器页面，无返回值。能力缺席时通过宿主导航打开机器入口。 */
export function openDeployHost(req: FrpDeployHostRequest) {
  void import('./setup').then(({ getFrpContext }) => {
    const ctx = getFrpContext()
    const call = ctx ? ctx.capabilities.call<{ request: FrpDeployHostRequest }, unknown>('deploy.open_hosts.v1', { request: req }) : Promise.reject(new Error('no context'))
    call.catch(() => openLink({ module: 'deploy', tab: 'hosts' }))
  })
}
