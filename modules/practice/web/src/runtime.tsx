import { EmptyState } from '@workbench/ui'
import { shellApi, useSlotPanels, type ShellApiInit } from '@workbench/shell'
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

/** 继续阅读所需的最小仓库摘要，进度由源码提供方解释。 */
export interface CodelabRepo {
  id: string
  display_name?: string
  cloned?: boolean
  last_active_at?: number
  next_step?: { index: number; total: number; file: string; line?: number; goal?: string; question?: string; symbol?: string; est_min?: number } | null
}

/** listRepos 无参数，异步返回继续阅读列表。宿主未装配、无权访问或读取失败时返回空列表。 */
export const codelabApi = {
  listRepos: async (): Promise<{ items: CodelabRepo[] }> => {
    const { getPracticeContext } = await import('./setup')
    const ctx = getPracticeContext()
    if (!ctx) return { items: [] }
    return ctx.capabilities.call<Record<string, never>, { items: CodelabRepo[] }>('codelab.list_repos.v1', {}).catch(() => ({ items: [] }))
  },
}

/** One of 源码's views (practice.codelab.views), or a notice while 源码 is off. */
export function CodelabView({ payload }: { payload: PracticeCodelabPayload }) {
  const [panel] = useSlotPanels<PracticeCodelabPayload>('practice.codelab.views', payload)
  if (!panel) return <EmptyState title="源码阅读模块未启用" description="" />
  const Render = panel.render
  return <Render payload={payload} ctx={undefined as any} />
}
