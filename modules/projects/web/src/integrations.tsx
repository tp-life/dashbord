import React, { type ReactNode } from 'react'

export type DeployTab = string
export type LocalTab = string
export type ProjectDeployPanelExtras = any

export interface ProjectLocal {
  services: any[]
  actions?: any
  openRun: (script?: any) => void
  [key: string]: any
}

export interface LocalSettings {
  sample_seconds: number
  [key: string]: any
}

export interface DeployControllerState {
  navItems: any[]
  nav?: any[]
  overlays: ReactNode
  projects: any[]
  deployments: any[]
  hosts: any[]
  refresh: () => void
  render: (...args: any[]) => ReactNode
  renderProject: (...args: any[]) => ReactNode
  renderPage: (...args: any[]) => ReactNode
  openCreate?: () => void
  commands?: any[]
  [key: string]: any
}

export interface LocalControllerState {
  available: boolean
  navItems?: any[]
  nav?: any[]
  overlays: ReactNode
  services: any[]
  actions?: any
  refresh: () => void
  render: (...args: any[]) => ReactNode
  renderPage: (...args: any[]) => ReactNode
  forProject?: (...args: any[]) => ProjectLocal | undefined
  openProjectRun: (project: any, script?: any) => void
  commands?: any[]
  [key: string]: any
}

export interface ProjectsHostIntegrations {
  useDeployController?: (onTab: (t: DeployTab) => void, onProject: (id: string, ref: string) => void) => DeployControllerState
  useLocalController?: (opts: any) => LocalControllerState
  LOCAL_KEYS?: Record<string, LocalTab>
  ServiceEditorModal?: React.ComponentType<any>
  ServiceTypeBadge?: React.ComponentType<any>
  FolderPickerModal?: React.ComponentType<any>
  ProjectAssetsCard?: React.ComponentType<any>
  LocalRunCard?: React.ComponentType<any>
  HostLink?: React.ComponentType<any>
}

let integrations: ProjectsHostIntegrations = {}

export function configureProjectsIntegrations(next: ProjectsHostIntegrations) {
  integrations = { ...integrations, ...next }
}

export function getProjectsIntegrations(): ProjectsHostIntegrations {
  return integrations
}

export const LOCAL_KEYS: Record<string, LocalTab> = new Proxy({} as Record<string, LocalTab>, {
  get(_target, prop) {
    if (typeof prop !== 'string') return undefined
    return integrations.LOCAL_KEYS?.[prop]
  },
  has(_target, prop) {
    if (typeof prop !== 'string') return false
    return Boolean(integrations.LOCAL_KEYS && prop in integrations.LOCAL_KEYS)
  },
  ownKeys() {
    return Object.keys(integrations.LOCAL_KEYS || {})
  },
  getOwnPropertyDescriptor(_target, prop) {
    if (typeof prop === 'string' && integrations.LOCAL_KEYS && prop in integrations.LOCAL_KEYS) {
      return { enumerable: true, configurable: true, value: integrations.LOCAL_KEYS[prop] }
    }
    return undefined
  },
})

const noopDeployController: DeployControllerState = {
  navItems: [],
  nav: [],
  overlays: null,
  projects: [],
  deployments: [],
  hosts: [],
  refresh: () => {},
  render: () => null,
  renderProject: () => null,
  renderPage: () => null,
  openCreate: () => {},
  commands: [],
}

const noopLocalController: LocalControllerState = {
  available: false,
  navItems: [],
  nav: [],
  overlays: null,
  services: [],
  refresh: () => {},
  render: () => null,
  renderPage: () => null,
  forProject: () => undefined,
  openProjectRun: () => {},
  commands: [],
}

export function useDeployController(
  onTab: (t: DeployTab) => void,
  onProject: (id: string, ref: string) => void,
): DeployControllerState {
  const hook = integrations.useDeployController
  if (hook) return hook(onTab, onProject)
  return noopDeployController
}

export function useLocalController(opts: any): LocalControllerState {
  const hook = integrations.useLocalController
  if (hook) return hook(opts)
  return noopLocalController
}

export function FolderPickerModal(props: {
  open: boolean
  initialPath?: string
  allowFile?: boolean
  title?: string
  onClose: () => void
  onSelect: (path: string) => void
  [key: string]: any
}) {
  const C = integrations.FolderPickerModal
  return C ? <C {...props} /> : null
}

export function HostLink(props: { hostId: string; name?: string; [key: string]: any }) {
  const C = integrations.HostLink
  if (C) return <C {...props} />
  return <span>{props.name || props.hostId || ''}</span>
}

export function LocalRunCard(props: { local: ProjectLocal; [key: string]: any }) {
  const C = integrations.LocalRunCard
  return C ? <C {...props} /> : null
}

export function ProjectAssetsCard(props: { projectId: string; projectName?: string; [key: string]: any }) {
  const C = integrations.ProjectAssetsCard
  return C ? <C {...props} /> : null
}

export function ServiceEditorModal(props: {
  mode: string
  project?: any
  onClose: () => void
  onSaved: (p: any) => void
  [key: string]: any
}) {
  const C = integrations.ServiceEditorModal
  return C ? <C {...props} /> : null
}

export function ServiceTypeBadge(props: { type?: string; [key: string]: any }) {
  const C = integrations.ServiceTypeBadge
  if (C) return <C {...props} />
  return <span className="ui-pill">{props.type || 'deploy'}</span>
}
