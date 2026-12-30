import { handleNotesAuth } from '@workbench-modules/notes/OfflineNotebook'
import { lazy, Suspense, type ComponentType } from 'react'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { lazyComponent, LazyMount } from '@workbench/ui'
import {
  AudioFloatingDock,
  configureMediaDocks,
  createWorkbenchHost,
  VideoFloatingDock,
  type ConnectorsCenterProps,
  useFeatures,
} from '@workbench/shell'
import { useMarketConnector } from './shell/useMarketConnector'
import { isDesktop } from './shell/desktop'
import { setupNotes } from '@workbench-modules/notes/setup'
import { notesManifest } from '@workbench-modules/notes/manifest'
import { setupRSS } from '@workbench-modules/rss/setup'
import { rssManifest } from '@workbench-modules/rss/manifest'
import { setupCollect } from '@workbench-modules/collect/setup'
import { collectManifest } from '@workbench-modules/collect/manifest'
import { setupWarnings } from '@workbench-modules/warnings/setup'
import { warningsManifest } from '@workbench-modules/warnings/manifest'
import { setupAssets } from '@workbench-modules/assets/setup'
import { assetsManifest } from '@workbench-modules/assets/manifest'
import { setupPractice } from '@workbench-modules/practice/setup'
import { practiceManifest } from '@workbench-modules/practice/manifest'
import { setupHot } from '@workbench-modules/hot/setup'
import { hotManifest } from '@workbench-modules/hot/manifest'
import { setupSchedule } from '@workbench-modules/schedule/setup'
import { scheduleManifest } from '@workbench-modules/schedule/manifest'
import { setupProjects } from '@workbench-modules/projects/setup'
import { projectsManifest } from '@workbench-modules/projects/manifest'
import { QuickCapture } from './components/QuickCapture'
import { setupDevtools, devtoolsManifest } from '@workbench-modules/devtools/routeImport'
import { setupCodelab } from '@workbench-modules/codelab/setup'
import { codelabManifest } from '@workbench-modules/codelab/manifest'
import { setupGitHub } from '@workbench-modules/github/setup'
import { githubManifest } from '@workbench-modules/github/manifest'
import { setupDeploy } from '@workbench-modules/deploy/setup'
import { deployManifest } from '@workbench-modules/deploy/manifest'
import { setupLocal } from '@workbench-modules/localsvc/setup'
import { localManifest } from '@workbench-modules/localsvc/manifest'
import { setupFrp } from '@workbench-modules/frp/setup'
import { frpManifest } from '@workbench-modules/frp/manifest'
import { searchRemoteCommandsV1, setupRemoteAccess } from '@workbench-modules/remoteaccess/setup'
import { remoteAccessManifest } from '@workbench-modules/remoteaccess/manifest'
import { CONNECTOR_MODULES } from './modules/registry'
import { useViewLater, ViewLaterProvider } from './shell/later'
import { createFallbackSearches } from './shell/globalSearch'
import { CopilotDock } from './components/copilot/CopilotDock'
import { shellBroker } from './shell/broker'
import { WorkbenchScheduleHost } from './shell/workbenchContext'
import { TerminalHost } from './shell/terminalHost'
import { useSettingsCommands } from './shell/settingsCommands'
import { flagshipSettings } from './shell/settingsConfig'
import { ModulePreloader, registerModulePreload } from './shell/preload'

/*
 * The panel is the kernel's WorkbenchShell (docs/plans/shell-convergence.md C5): this file only
 * declares the flagship's pages, overlays, docks, settings tabs, extensions center and palette extras.
 * Rail, ⌘K and home tables: shell/shellModules.tsx; services: shell/hostConfig.ts.
 */

type Page = ComponentType<{ active: boolean }>
const page = (id: string, load: () => Promise<Page>, companions?: (() => Promise<unknown>)[]) => {
  let promise: Promise<{ default: ComponentType<any> }> | null = null
  const once = () => {
    if (!promise) {
      promise = load().then(
        (C) => ({ default: C as ComponentType<any> }),
        (err) => {
          promise = null
          throw err
        },
      )
    }
    return promise
  }
  registerModulePreload(id, once, companions)
  return once
}

const PAGE_COMPANIONS: Record<string, (() => Promise<unknown>)[]> = {
  projects: [
    () => import('@workbench-modules/deploy/NavSection'),
    () => import('@workbench-modules/localsvc/NavSection'),
  ],
  notes: [() => import('@workbench-modules/notes/NotePage')],
}

/*
 * Builtin modules are code-split: each loads as its own chunk on first visit and stays mounted
 * afterwards. They lay themselves out (ShellLayout), hence fullBleed.
 */
const PAGES: [string, () => Promise<Page>][] = [
  ['projects', () => import('@workbench-modules/projects/ProjectsModule').then((m) => m.ProjectsModule)],
  ['network', () => import('./shell/NetworkPage').then((m) => m.NetworkPage)],
  ['schedule', () => import('@workbench-modules/schedule/ScheduleModule').then((m) => m.ScheduleModule)],
  ['notes', () => import('@workbench-modules/notes/NotesModule').then((m) => m.NotesModule)],
  ['collect', () => import('@workbench-modules/collect/CollectModule').then((m) => m.CollectModule)],
  ['assets', () => import('@workbench-modules/assets/AssetsModule').then((m) => m.AssetsModule)],
  ['rss', () => import('@workbench-modules/rss/RSSModule').then((m) => m.RSSModule)],
  ['hot', () => import('@workbench-modules/hot/HotModule').then((m) => m.HotModule)],
  ['practice', () => import('@workbench-modules/practice/PracticeModule').then((m) => m.PracticeModule)],
  ['github', () => import('@workbench-modules/github/GitHubModule').then((m) => m.GitHubModule)],
  ['devtools', () => import('@workbench-modules/devtools/DevtoolsModule').then((m) => m.DevtoolsModule)],
]
/*
 * Module registrations (service-registry Phase 1+): what a module declares and contributes when it is
 * switched on (slots, slash commands, frontend capabilities). Imported from each module's small setup
 * file so the pages stay in their own chunks.
 */
const SETUPS: Record<string, WorkbenchModuleUI['setup']> = {
  notes: setupNotes,
  rss: setupRSS,
  collect: setupCollect,
  warnings: setupWarnings,
  assets: setupAssets,
  practice: setupPractice,
  hot: setupHot,
  schedule: setupSchedule,
  projects: setupProjects,
  codelab: setupCodelab,
  devtools: setupDevtools,
  github: setupGitHub,
  deploy: setupDeploy,
  local: setupLocal,
  frp: setupFrp,
  remote_access: setupRemoteAccess,
}
const MANIFESTS: Record<string, WorkbenchModuleUI['manifest']> = {
  notes: notesManifest,
  rss: rssManifest,
  collect: collectManifest,
  warnings: warningsManifest,
  assets: assetsManifest,
  practice: practiceManifest,
  hot: hotManifest,
  schedule: scheduleManifest,
  projects: projectsManifest,
  codelab: codelabManifest,
  devtools: devtoolsManifest,
  github: githubManifest,
  deploy: deployManifest,
  local: localManifest,
  frp: frpManifest,
  remote_access: remoteAccessManifest,
}
const MODULES: WorkbenchModuleUI[] = [
  ...PAGES.map(([id, load]): WorkbenchModuleUI => ({ id, title: id, fullBleed: true, lazyPage: page(id, load, PAGE_COMPANIONS[id]), setup: SETUPS[id], manifest: MANIFESTS[id] })),
  // Modules without a page of their own that still contribute to other modules' slots.
  ...Object.keys(SETUPS)
    .filter((id) => !PAGES.some(([p]) => p === id))
    .map((id): WorkbenchModuleUI => ({ id, title: id, setup: SETUPS[id], manifest: MANIFESTS[id] })),
]

const DesktopBridge = lazy(() => import('./shell/DesktopBridge').then((m) => ({ default: m.DesktopBridge })))
const ScheduleReminders = lazy(() => import('@workbench-modules/schedule/ScheduleModule').then((m) => ({ default: m.ScheduleReminders })))
const CollectHost = lazy(() => import('@workbench-modules/collect/Host').then((m) => ({ default: m.CollectHost })))
const MarketAlerts = lazy(() => import('./shell/ExternalMarket').then((m) => ({ default: m.MarketAlerts })))
const ConnectorsModal = lazy(() => import('./components/ConnectorsModal').then((m) => ({ default: m.ConnectorsModal as ComponentType<ConnectorsCenterProps> })))
const TrackCollectButton = lazyComponent(() => import('@workbench-modules/collect/Button').then((m) => m.TrackCollectButton))
const PanelOpenWarningsModal = lazyComponent(() => import('@workbench-modules/warnings/WarningsUI').then((m) => m.PanelOpenWarningsModal))
const LaterDrawerLazy = lazy(() => import('./components/LaterDrawer').then((m) => ({ default: m.LaterDrawer })))
const ListenDockLazy = lazy(() => import('./components/ListenDock').then((m) => ({ default: m.ListenDock })))

function LaterDrawerHost() {
  const { open } = useViewLater()
  return (
    <LazyMount when={open}>
      <LaterDrawerLazy />
    </LazyMount>
  )
}

function ListenDockHost() {
  const { enabled } = useFeatures()
  return enabled('rss') ? (
    <Suspense fallback={null}>
      <ListenDockLazy />
    </Suspense>
  ) : null
}

/** Tauri desktop shell glue (tray / shortcut → ⌘K, notification clicks, backend takeover); nothing in a browser. */
function DesktopHost() {
  if (!isDesktop()) return null
  return (
    <Suspense fallback={null}>
      <DesktopBridge />
    </Suspense>
  )
}

/** 无参数，按本机状态挂载后台订阅，返回宿主节点。外部页面未就绪时不订阅其通知，无外部错误。 */
function ModuleHosts() {
  const market = useMarketConnector()
  const { enabled } = useFeatures()
  return (
    <Suspense fallback={null}>
      {enabled('schedule') && <ScheduleReminders />}
      {market && <MarketAlerts />}
      {enabled('collect') && <CollectHost />}
    </Suspense>
  )
}

// The kernel's audio and video docks: 稍后看 (reader) and 收藏 on article tracks. The later list
// is also what modules read through useHostLater (阅读's later toggles).
configureMediaDocks({ useLater: useViewLater, CollectButton: TrackCollectButton })

// Connector modules with their own page (tailscale lives inside 组网).
const CONNECTOR_PAGES = Object.fromEntries(
  Object.entries(CONNECTOR_MODULES)
    .filter(([id]) => id !== 'tailscale')
    .map(([id, m]) => [id, m.component]),
)

export const flagshipApp = createWorkbenchHost({
  keyPrefix: 'dashbord',
  brand: { app_id: 'dashbord', app_name: 'Dashbord', storage_prefix: 'dashbord' },
  strictMode: true,
  modules: MODULES,
  broker: shellBroker,
  // Plugin cards mount through the flagship's own slot host (PluginMount): the default broker port.
  moduleFeature: { books: 'rss' },
  extensions: true,
  providers: [ViewLaterProvider, WorkbenchScheduleHost],
  overlays: [ModulePreloader, DesktopHost, ModuleHosts, PanelOpenWarningsModal, LaterDrawerHost, CopilotDock, QuickCapture],
  cornerDock: [TerminalHost, AudioFloatingDock, ListenDockHost],
  floating: [VideoFloatingDock],
  settings: flagshipSettings,
  ConnectorsCenter: ConnectorsModal,
  connectorPages: CONNECTOR_PAGES,
  useCommands: useSettingsCommands,
  // 组合根仅登记远程访问公开的检索插槽，移除模块时可省略此参数。
  searches: createFallbackSearches(searchRemoteCommandsV1),
  moduleLabels: { deploy: '部署', local: '本机' },
  onAuthStatus: (st) => {
    handleNotesAuth(Boolean(st?.authenticated || st?.auth_required === false))
    if (st?.app_name && st.app_name !== 'Dashbord') document.title = `${st.app_name} — 模块化宿主架构预览`
  },
  setupHint: (
    <>
      在服务器上运行 <code className="rounded bg-canvas px-1 py-0.5 font-mono text-[11px]">journalctl -u dashbord | grep 初始化令牌</code> 查看。登录后请立即设置访问口令，令牌随即失效。
    </>
  ),
})
