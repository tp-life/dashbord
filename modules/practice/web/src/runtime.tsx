import type { ComponentType } from 'react'
import { EmptyState } from '@workbench/ui'
import { shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The practice module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services come from @workbench/shell / @workbench/ui under the names the module's code uses.
 * The 源码 (codelab) views are integrations the distribution supplies with
 * configurePracticeIntegrations.
 */

export {
  Card,
  Dialog,
  EmptyState,
  Field,
  MeterBar,
  Notice,
  Page,
  PageHeader,
  PaneSaveBar,
  Pill,
  RowMenu,
  SearchField,
  Segmented,
  SettingRow,
  StatGrid,
  StatTile,
  Switch,
  Tag,
  Toolbar,
  Widget,
  type UIKitTone as Tone,
} from '@workbench/ui'
export {
  AIStatusCard,
  CodeEditor,
  Markdown,
  ModuleDisabled,
  ShellLayout,
  ShellSidebarNav as SidebarNav,
  emitSettingsChanged,
  moduleSettingsTab,
  readHash,
  useCapability,
  useFeatures,
  useLiveEvent,
  useModuleSettingsTab,
  useRegisterShellCommands as useRegisterCommands,
  useShellChrome as useShell,
  writeHash,
  type ShellCommand as CommandItem,
  type SidebarNavItem as NavItem,
} from '@workbench/shell'
export { openRefEvent } from '@workbench/shell'

/** Capabilities the module checks (host feature probes). */
export const CAP = { codeRunner: 'practice.run' } as const

export type ApiRequestInit = ShellApiInit

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}

// ---------------------------------------------------------------- integrations (源码 / codelab)

export interface CodelabRepo {
  id: string
  name: string
  lang?: string
  description?: string
  updated_at?: number | string
  progress?: { done?: number; total?: number }
  [key: string]: any
}

export interface PracticeIntegrations {
  codelabApi?: { listRepos: () => Promise<{ items: CodelabRepo[] }> }
  ReposOverview?: ComponentType<any>
  RecommendedView?: ComponentType<any>
  RepoReader?: ComponentType<any>
}

const integ: PracticeIntegrations = {}

export function configurePracticeIntegrations(patch: PracticeIntegrations) {
  Object.assign(integ, patch)
}

export const codelabApi = {
  listRepos: (): Promise<{ items: CodelabRepo[] }> => (integ.codelabApi ? integ.codelabApi.listRepos() : Promise.resolve({ items: [] })),
}

function Unavailable() {
  return <EmptyState title="源码阅读模块未启用" description="" />
}

export function ReposOverview(props: any) {
  const C = integ.ReposOverview || Unavailable
  return <C {...props} />
}

export function RecommendedView(props: { onAdded: (repo: CodelabRepo) => void; [key: string]: any }) {
  const C = integ.RecommendedView || Unavailable
  return <C {...props} />
}

export function RepoReader(props: any) {
  const C = integ.RepoReader || Unavailable
  return <C {...props} />
}
