import { LayoutGrid } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'
import { projectsMeta } from '@workbench-modules/projects/meta'
import { devtoolsMeta } from '@workbench-modules/devtools/meta'
import { scheduleMeta } from '@workbench-modules/schedule/meta'
import { notesMeta } from '@workbench-modules/notes/meta'
import { collectMeta } from '@workbench-modules/collect/meta'
import { assetsMeta } from '@workbench-modules/assets/meta'
import { rssMeta } from '@workbench-modules/rss/meta'
import { githubMeta } from '@workbench-modules/github/meta'
import { marketMeta } from '@workbench-modules/market/meta'
import { hotMeta } from '@workbench-modules/hot/meta'
import { practiceMeta } from '@workbench-modules/practice/meta'
import { codelabMeta } from '@workbench-modules/codelab/meta'
import { networkMeta } from '../modules/tailscale/meta'
import type { ModuleId } from './context'

export type SidebarGroup = '工作' | '效率' | '信息' | '学习' | '扩展'

export const SIDEBAR_GROUPS: readonly SidebarGroup[] = ['工作', '效率', '信息', '学习', '扩展']

export interface BuiltinModuleDef {
  id: ModuleId
  label: string
  sub: string
  icon: any
  group?: SidebarGroup
  locked?: boolean
  defaultEnabled: boolean
  isNew?: boolean
  /** Has its own switch, settings and widgets, but its pages live inside this module (no rail entry). */
  mergedInto?: ModuleId
}

export const HOME_MODULE_DEF: BuiltinModuleDef = {
  id: 'home',
  label: '工作台',
  sub: '所有模块的状态总览',
  icon: LayoutGrid,
  locked: true,
  defaultEnabled: true,
}

/**
 * Rail metadata (label, sub, icon, group, isNew, mergedInto) comes from each module's meta.ts, which
 * its WorkbenchModuleUI declaration spreads (shell convergence C5). The flagship adds its rail order
 * and the frontend default of the feature switch (the backend manifest decides). Home blocks and their
 * features: workbench/homeRegistry.tsx, checked against the backend by cmd/dashbord/home_frontend_test.go.
 */
const builtin = (m: WorkbenchModuleMeta, defaultEnabled: boolean): BuiltinModuleDef => ({
  id: m.id,
  label: m.title,
  sub: m.subtitle || '',
  icon: m.iconComponent,
  group: m.group as SidebarGroup | undefined,
  defaultEnabled,
  ...(m.isNew ? { isNew: true } : {}),
  ...(m.mergedInto ? { mergedInto: m.mergedInto } : {}),
})

export const BUILTIN_MODULES: readonly BuiltinModuleDef[] = [
  builtin(projectsMeta, true),
  builtin(networkMeta, true),
  builtin(devtoolsMeta, false),
  builtin(scheduleMeta, true),
  builtin(notesMeta, true),
  builtin(collectMeta, false),
  builtin(assetsMeta, false),
  builtin(rssMeta, true),
  builtin(githubMeta, false),
  builtin(marketMeta, true),
  builtin(hotMeta, false),
  builtin(practiceMeta, false),
  builtin(codelabMeta, false),
]

export const ALL_BUILTIN_IDS: readonly ModuleId[] = [
  'home',
  'local',
  ...BUILTIN_MODULES.map((m) => m.id),
]

export const BUILTIN_BY_ID: Record<string, BuiltinModuleDef> = Object.fromEntries(
  [HOME_MODULE_DEF, ...BUILTIN_MODULES].map((m) => [m.id, m]),
)

/** Whether a module has pages to show: it is enabled itself, or a module merged into it is. */
export function modulePageEnabled(id: ModuleId, enabled: (id: string) => boolean): boolean {
  return enabled(id) || BUILTIN_MODULES.some((m) => m.mergedInto === id && enabled(m.id))
}

