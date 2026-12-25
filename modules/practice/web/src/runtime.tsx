import { EmptyState } from '@workbench/ui'
import { shellApi, useSlotPanels, type ShellApiInit } from '@workbench/shell'
import type { CodelabFrontendCapabilities, CodelabRepoSummary } from '@workbench-modules/codelab/contract'
import type { PracticeCodelabPayload } from './contract'

/*
 * The practice module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services come from @workbench/shell / @workbench/ui under the names the module's code uses.
 * 源码 (codelab) renders its views into practice.codelab.views and lists its repositories through
 * codelab.list_repos.v1.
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

// ---------------------------------------------------------------- 源码 (codelab)

export type { CodelabRepoSummary as CodelabRepo } from '@workbench-modules/codelab/contract'

/** 源码's repositories (codelab.list_repos.v1; none while 源码 is off). */
export const codelabApi = {
  listRepos: async (): Promise<{ items: CodelabRepoSummary[] }> => {
    const { getPracticeContext } = await import('./setup')
    const ctx = getPracticeContext()
    if (!ctx) return { items: [] }
    type List = CodelabFrontendCapabilities['codelab.list_repos.v1']
    return ctx.capabilities.call<List['req'], List['res']>('codelab.list_repos.v1', {}).catch(() => ({ items: [] }))
  },
}

/** One of 源码's views (practice.codelab.views), or a notice while 源码 is off. */
export function CodelabView({ payload }: { payload: PracticeCodelabPayload }) {
  const [panel] = useSlotPanels<PracticeCodelabPayload>('practice.codelab.views', payload)
  if (!panel) return <EmptyState title="源码阅读模块未启用" description="" />
  const Render = panel.render
  return <Render payload={payload} ctx={undefined as any} />
}
