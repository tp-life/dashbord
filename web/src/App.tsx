import { lazy, Suspense, useEffect, type ComponentType } from 'react'
import type { WorkbenchModuleUI } from '@workbench/sdk'
import { createWorkbenchHost, type ConnectorsCenterProps, type SettingsCenterProps } from '@workbench/shell'
import { isDesktop } from './shell/desktop'
import { AudioFloatingDock } from './components/AudioDock'
import { ListenDock } from './components/ListenDock'
import { LaterDrawer } from './components/LaterDrawer'
import { VideoFloatingDock } from './components/VideoDock'
import './shell/localsvcHost'
import './shell/frpHost'
import './shell/deployHost'
import { PanelOpenWarningsModal } from '@workbench-modules/warnings/WarningsUI'
import { CONNECTOR_MODULES } from './modules/registry'
import { ViewLaterProvider } from './shell/later'
import { useFeatures } from './shell/features'
import { notifyModuleMounted } from './shell/live'
import { FALLBACK_SEARCHES } from './shell/globalSearch'
import { LegacyOutboxDrain } from './shell/legacyOutboxDrainHost'
import { shellBroker } from './shell/broker'
import { WorkbenchScheduleHost } from './shell/workbenchContext'
import { TerminalHost } from './shell/terminalHost'
import { useSettingsCommands } from './shell/settingsCommands'
import type { PanelSettingsTab } from './shell/context'
import './shell/notesHost'
import './shell/projectsHost'
import { loadGitHubPageIntegrations } from './shell/githubHost'
import './shell/hotHost'
import './shell/collectHost'
import './shell/practiceHost'
import './shell/codelabHost'
import './shell/rssHost'
import { ProjectsCapabilityHost } from './shell/projectsHost/ProjectsCapabilityHost'

/*
 * The panel is the kernel's WorkbenchShell (docs/plans/shell-convergence.md C5): this file only
 * declares the flagship's pages, overlays, docks, settings and extensions centers and palette extras.
 * Rail, ⌘K and home tables: shell/shellModules.tsx; services: shell/hostConfig.ts.
 */

type Page = ComponentType<{ active: boolean }>
const page = (load: () => Promise<Page>) => () => load().then((C) => ({ default: C as ComponentType<any> }))

/*
 * Builtin modules are code-split: each loads as its own chunk on first visit and stays mounted
 * afterwards. They lay themselves out (ShellLayout), hence fullBleed.
 */
const PAGES: [string, () => Promise<Page>][] = [
  ['projects', () => import('@workbench-modules/projects/ProjectsModule').then((m) => m.ProjectsModule)],
  ['network', () => import('./modules/tailscale/TailscaleModule').then((m) => m.TailscaleModule)],
  ['schedule', () => import('@workbench-modules/schedule/ScheduleModule').then((m) => m.ScheduleModule)],
  ['notes', () => import('@workbench-modules/notes/NotesModule').then((m) => m.NotesModule)],
  ['collect', () => import('@workbench-modules/collect/CollectModule').then((m) => m.CollectModule)],
  ['assets', () => import('@workbench-modules/assets/AssetsModule').then((m) => m.AssetsModule)],
  ['rss', () => import('@workbench-modules/rss/RSSModule').then((m) => m.RSSModule)],
  ['market', () => import('@workbench-modules/market/MarketModule').then((m) => m.MarketModule)],
  ['hot', () => import('@workbench-modules/hot/HotModule').then((m) => m.HotModule)],
  ['practice', () => import('@workbench-modules/practice/PracticeModule').then((m) => m.PracticeModule)],
  ['github', () => Promise.all([import('@workbench-modules/github/GitHubModule'), loadGitHubPageIntegrations()]).then(([m]) => m.GitHubModule)],
  ['devtools', () => import('@workbench-modules/devtools/DevtoolsModule').then((m) => m.DevtoolsModule)],
]
const MODULES: WorkbenchModuleUI[] = PAGES.map(([id, load]) => ({ id, title: id, fullBleed: true, lazyPage: page(load) }))

const DesktopBridge = lazy(() => import('./shell/DesktopBridge').then((m) => ({ default: m.DesktopBridge })))
const ScheduleReminders = lazy(() => import('@workbench-modules/schedule/ScheduleModule').then((m) => ({ default: m.ScheduleReminders })))
const CollectHost = lazy(() => import('@workbench-modules/collect/Host').then((m) => ({ default: m.CollectHost })))
const MarketAlerts = lazy(() => import('@workbench-modules/market/Host').then((m) => ({ default: m.MarketAlerts })))
// The market detail drawer is mounted at shell level: once it is, market refs (openLink) dispatch to it
// without waiting for the 行情 page itself.
const MarketDetailHost = lazy(() =>
  import('@workbench-modules/market/Host').then((m) => ({
    default: function MarketDetailMounted() {
      useEffect(() => notifyModuleMounted('market'), [])
      return <m.MarketDetailHost />
    },
  })),
)
const PanelSettingsModal = lazy(() => import('./components/PanelSettingsModal').then((m) => ({ default: m.PanelSettingsModal as unknown as ComponentType<SettingsCenterProps & { env: any }> })))
const ConnectorsModal = lazy(() => import('./components/ConnectorsModal').then((m) => ({ default: m.ConnectorsModal as ComponentType<ConnectorsCenterProps> })))

/** Background hosts of enabled modules (reminders, alerts, the desktop bridge). */
function ModuleHosts() {
  const { enabled } = useFeatures()
  return (
    <Suspense fallback={null}>
      {isDesktop() && <DesktopBridge />}
      {enabled('schedule') && <ScheduleReminders />}
      {enabled('market') && <MarketAlerts />}
      {enabled('collect') && <CollectHost />}
    </Suspense>
  )
}

function MarketDetail() {
  const { enabled } = useFeatures()
  return <Suspense fallback={null}>{enabled('market') && <MarketDetailHost />}</Suspense>
}

const SETTINGS_LINK_TABS: PanelSettingsTab[] = ['general', 'features', 'sync', 'desktop', 'ai', 'git', 'ssh-keys', 'cloudflare']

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
  overlays: [ProjectsCapabilityHost, LegacyOutboxDrain, ModuleHosts, PanelOpenWarningsModal, LaterDrawer, MarketDetail],
  cornerDock: [TerminalHost, AudioFloatingDock, ListenDock],
  floating: [VideoFloatingDock],
  SettingsCenter: PanelSettingsModal,
  ConnectorsCenter: ConnectorsModal,
  connectorPages: CONNECTOR_PAGES,
  useCommands: useSettingsCommands,
  searches: FALLBACK_SEARCHES,
  moduleLabels: { deploy: '部署', local: '本机' },
  normalizeSettingsTab: (tab) => (SETTINGS_LINK_TABS.includes(tab as PanelSettingsTab) ? (tab as string) : 'general'),
  onAuthStatus: (st) => {
    if (st?.app_name && st.app_name !== 'Dashbord') document.title = `${st.app_name} — 模块化宿主架构预览`
  },
  setupHint: (
    <>
      在服务器上运行 <code className="rounded bg-canvas px-1 py-0.5 font-mono text-[11px]">journalctl -u dashbord | grep 初始化令牌</code> 查看。登录后请立即设置访问口令，令牌随即失效。
    </>
  ),
})
