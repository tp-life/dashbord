import { Logo } from './ui/Logo'
import './shell/pluginHost' // configures the kernel plugin runtime before anything renders
import { isDesktop } from './shell/desktop'
import { promptPwaInstall, usePwaInstall } from './shell/pwa'
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { AlertCircle, ArrowUpRight, Blocks, CheckCircle2, Cloud, GitBranch, Globe, KeyRound, Loader2, Lock, Monitor, Moon, Puzzle, Settings, Sparkles, Sun, X, Webhook } from 'lucide-react'
import { AppShell, HOME_MODULE, useSwitcherModules } from './shell/Layout'
import { usePresence } from './shell/motion'
import { useThemeController } from './shell/theme'
import { api, AUTH_LOST_EVENT } from './api'
import { COMPACT_QUERY, MOBILE_QUERY, useMediaQuery } from './hooks/useMediaQuery'
import { AudioFloatingDock } from './components/AudioDock'
import { ListenDock } from './components/ListenDock'
import { LaterDrawer } from './components/LaterDrawer'
import { VideoFloatingDock } from './components/VideoDock'
import { ConfirmModal, type ConfirmState } from './components/ConfirmModal'
import { HostDrawer } from './components/HostDrawer'
import { hostConfirm, hostOpenReactDrawer, hostToast, registerShellUIDelegate, type HostDrawerState, type HostUIApi } from './shell/hostUI'
import { ModuleDisabled } from './components/ModuleDisabled'
import './shell/warningsHost'
import './shell/localsvcHost'
import './shell/frpHost'
import './shell/deployHost'
import { PanelOpenWarningsModal } from '@workbench-modules/warnings/WarningsUI'
import { CONNECTOR_MODULES } from './modules/registry'
import { AudioPlayerProvider } from './shell/audio'
import { ViewLaterProvider } from './shell/later'
import { VideoPlayerProvider } from './shell/video'
import { ShellContext, useShell, type CommandItem, type CommandSearch, type ModuleId, type ModuleManifest, type NotifyOptions, type PanelSettingsTab, type ShellApi } from './shell/context'
import { MENU_KEYWORDS } from './shell/menuKeywords'
import { ALL_BUILTIN_IDS, BUILTIN_BY_ID, modulePageEnabled } from './shell/builtinModules'
import { FeaturesProvider, useFeatures } from './shell/features'
import { canonicalModule, isKnownModule, LOCATION_EVENT, readHash } from './shell/hash'
import { LiveProvider, notifyModuleMounted, OPEN_PANEL_EVENT, openLink, useLiveEvent, type OpenPanelRequest, type UiLink } from './shell/live'
import { FALLBACK_SEARCHES } from './shell/globalSearch'
import { LegacyOutboxDrain } from './shell/legacyOutboxDrainHost'
import { HomeModule } from './workbench/HomeModule'
import { ErrorToasts, NotificationCenter, SyncAlerts } from './workbench/NotificationCenter'
import type { AuthStatus, Host } from './types'
import { PluginPages, PluginRuntimeBridge, RightDockHost } from '@workbench/shell'
import { UIConfirmProvider, type DiscardConfirm } from '@workbench/ui'
import { BuiltinSlotBridge } from './shell/builtinSlots'
import { WorkbenchScheduleHost } from './shell/workbenchContext'
import './shell/notesHost'
import './shell/projectsHost'
import './shell/devtoolsHost'
import { loadGitHubPageIntegrations } from './shell/githubHost'
import './shell/hotHost'
import './shell/marketHost'
import './shell/collectHost'
import './shell/assetsHost'
import './shell/practiceHost'
import './shell/codelabHost'
import './shell/rssHost'
import { ProjectsCapabilityHost } from './shell/projectsHost/ProjectsCapabilityHost'
import { pagePlugins, usePlugins } from '@workbench/shell'
import type { TermSession } from './components/TerminalDock'
import { startPolling } from './hooks/usePolling'

const TerminalDock = lazy(() => import('./components/TerminalDock'))
const PanelSettingsModal = lazy(() => import('./components/PanelSettingsModal').then((m) => ({ default: m.PanelSettingsModal })))
const ConnectorsModal = lazy(() => import('./components/ConnectorsModal').then((m) => ({ default: m.ConnectorsModal })))

/*
 * Builtin modules are code-split: each loads as its own chunk so the first paint only pays for the
 * shell, the workbench and the module being opened. See BUILTIN_PAGES / useStagedMount below.
 */
type ModulePage = React.ComponentType<{ active: boolean }>
const BUILTIN_PAGES: Partial<Record<ModuleId, React.LazyExoticComponent<ModulePage>>> = {
  projects: lazy(() => import('@workbench-modules/projects/ProjectsModule').then((m) => ({ default: m.ProjectsModule }))),
  network: lazy(() => import('./modules/tailscale/TailscaleModule').then((m) => ({ default: m.TailscaleModule }))),
  schedule: lazy(() => import('@workbench-modules/schedule/ScheduleModule').then((m) => ({ default: m.ScheduleModule }))),
  notes: lazy(() => import('@workbench-modules/notes/NotesModule').then((m) => ({ default: m.NotesModule }))),
  collect: lazy(() => import('@workbench-modules/collect/CollectModule').then((m) => ({ default: m.CollectModule }))),
  assets: lazy(() => import('@workbench-modules/assets/AssetsModule').then((m) => ({ default: m.AssetsModule }))),
  rss: lazy(() => import('@workbench-modules/rss/RSSModule').then((m) => ({ default: m.RSSModule }))),
  market: lazy(() => import('@workbench-modules/market/MarketModule').then((m) => ({ default: m.MarketModule }))),
  hot: lazy(() => import('@workbench-modules/hot/HotModule').then((m) => ({ default: m.HotModule }))),
  practice: lazy(() => import('@workbench-modules/practice/PracticeModule').then((m) => ({ default: m.PracticeModule }))),
  github: lazy(() =>
    Promise.all([import('@workbench-modules/github/GitHubModule'), loadGitHubPageIntegrations()]).then(([m]) => ({ default: m.GitHubModule })),
  ),
  devtools: lazy(() => import('@workbench-modules/devtools/DevtoolsModule').then((m) => ({ default: m.DevtoolsModule }))),
}
const BUILTIN_PAGE_ORDER = Object.keys(BUILTIN_PAGES) as ModuleId[]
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

/** Placeholder while the active module's chunk downloads (only shown for the module on screen). */
function ModuleLoading() {
  return (
    <div className="flex h-full min-h-[50vh] w-full items-center justify-center gap-2 text-[13px] text-muted">
      <Loader2 className="h-4 w-4 animate-spin" />
      加载中…
    </div>
  )
}

/**
 * Builtin modules mount lazily on first visit (like connector modules and plugin pages) and stay
 * mounted afterwards so state survives switching. This avoids loading and holding all 10 feature
 * bundles, React trees and initial API payloads in WebView/browser memory on startup.
 */
function useLazyVisitMount(module: ModuleId): (id: ModuleId) => boolean {
  const [seen, setSeen] = useState<Record<string, boolean>>(() => ({ [module]: true }))
  useEffect(() => {
    setSeen((s) => (s[module] ? s : { ...s, [module]: true }))
  }, [module])
  return useCallback((id: ModuleId) => !!seen[id], [seen])
}

/** Runs after a lazy module mounts inside Suspense so queued cross-module link events can flush. */
function ModuleMountedSignal({ id }: { id: ModuleId }) {
  useEffect(() => {
    notifyModuleMounted(id)
  }, [id])
  return null
}
const CommandPalette = lazy(() => import('./shell/CommandPalette').then((m) => ({ default: m.CommandPalette })))

interface ToastItem {
  id: number
  msg: string
  isError?: boolean
  leaving?: boolean
  duration: number
  link?: UiLink
  actionLabel?: string
  onClick?: () => void
  buttons?: NotifyOptions['buttons']
}

const TOAST_MS = 4500
const TOAST_EXIT_MS = 160

/** How long a toast stays: errors longer, and long messages get time to be read (capped at 20s). */
function toastDuration(msg: string, isError: boolean): number {
  const base = isError ? 8000 : TOAST_MS
  return Math.min(20000, Math.max(base, msg.length * 60))
}

function initialModule(): ModuleId {
  const h = readHash()
  if (h.module) return h.module
  try {
    const saved = localStorage.getItem('dashbord_module')
    if (saved && isKnownModule(canonicalModule(saved))) return canonicalModule(saved)
  } catch {
    // ignore
  }
  return 'home'
}

/** Unified bottom-right corner dock for minimized terminals and the background podcast player; publishes --corner-dock-h for toasts. */
function CornerDock({ children }: { children: React.ReactNode }) {
  const ref = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const sync = () => {
      const h = Math.ceil(el.getBoundingClientRect().height)
      document.documentElement.style.setProperty('--corner-dock-h', h > 0 ? `${h + 10}px` : '0px')
    }
    sync()
    const ro = new ResizeObserver(sync)
    ro.observe(el)
    return () => {
      ro.disconnect()
      document.documentElement.style.setProperty('--corner-dock-h', '0px')
    }
  }, [])
  return (
    <div ref={ref} className="pointer-events-none fixed bottom-[calc(var(--mobile-nav-h,0px)+var(--ticker-h,0px)+1rem)] right-[calc(var(--right-dock-w,0px)+0.75rem)] z-[65] flex max-w-[calc(100vw-1.5rem)] flex-col items-end gap-2 sm:right-[calc(var(--right-dock-w,0px)+1rem)] sm:max-w-[calc(100vw-2rem)]">
      {children}
    </div>
  )
}

function EnabledShellBody({
  module,
  setModule,
  connectors,
  visited,
  cmdPresenceMounted,
  cmdOpen,
  setCmdOpen,
  commandMap,
  searchMap,
  themeCommands,
}: {
  module: ModuleId
  setModule: (m: ModuleId) => void
  connectors: ModuleManifest[]
  visited: Record<string, boolean>
  cmdPresenceMounted: boolean
  cmdOpen: boolean
  setCmdOpen: (open: boolean) => void
  commandMap: Partial<Record<ModuleId, CommandItem[]>>
  searchMap: Partial<Record<ModuleId, CommandSearch>>
  themeCommands: CommandItem[]
}) {
  const { enabled } = useFeatures()
  const shouldMount = useLazyVisitMount(module)
  const { openConnectors } = useShell()
  const switcherModules = useSwitcherModules()

  const isDisabledBuiltin = Boolean(BUILTIN_BY_ID[module] && !BUILTIN_BY_ID[module].locked && !modulePageEnabled(module, enabled))

  const moduleLabels = useMemo<Record<string, string>>(() => {
    const map: Record<string, string> = {
      home: HOME_MODULE.label,
      deploy: '部署',
      local: '本机',
    }
    for (const m of switcherModules) map[m.id] = m.label
    return map
  }, [switcherModules])

  const menuCommands = useMemo<CommandItem[]>(() => {
    const connectorTitleById = new Map(connectors.map((c) => [c.id, c.title]))
    const railItems = [HOME_MODULE, ...switcherModules]
    const items: CommandItem[] = railItems.map((m) => {
      const extra = MENU_KEYWORDS[m.id] || []
      const cTitle = connectorTitleById.get(m.id)
      const keywords = [m.id, ...(m.group ? [m.group] : []), ...(cTitle && cTitle !== m.label ? [cTitle] : []), ...extra]
      return {
        id: `menu:${m.id}`,
        category: '菜单栏',
        title: m.label,
        sub: m.sub,
        keywords,
        badge: module === m.id ? '当前' : m.group || '',
        icon: m.icon,
        module: m.id,
        run: () => setModule(m.id),
      }
    })
    items.push({
      id: 'menu:connectors',
      category: '菜单栏',
      title: '扩展中心',
      sub: '外部工具与前端插件',
      keywords: ['connectors', 'extensions', 'plugins', 'kuozhan', 'chajian', '扩展', '插件', '外部工具'],
      badge: '扩展',
      icon: Puzzle,
      module,
      run: () => openConnectors(),
    })
    return items
  }, [connectors, module, openConnectors, setModule, switcherModules])

  const commands = useMemo(() => {
    const list: CommandItem[] = [...menuCommands]
    for (const [mid, items] of Object.entries(commandMap)) {
      if (!items) continue
      if (BUILTIN_BY_ID[mid] && !modulePageEnabled(mid, enabled)) continue
      list.push(...items)
    }
    return [...list, ...themeCommands]
  }, [menuCommands, commandMap, themeCommands, enabled])

  const searches = useMemo(() => {
    const list: CommandSearch[] = []
    const covered = new Set<string>()
    for (const [mid, fn] of Object.entries(searchMap)) {
      if (!fn) continue
      if (BUILTIN_BY_ID[mid] && !enabled(mid)) continue
      covered.add(mid)
      list.push(fn)
    }
    for (const [mid, fn] of Object.entries(FALLBACK_SEARCHES)) {
      if (!fn || covered.has(mid)) continue
      if (BUILTIN_BY_ID[mid] && !enabled(mid)) continue
      list.push(fn)
    }
    return list
  }, [searchMap, enabled])

  return (
    <>
      <Suspense fallback={null}>
        {isDesktop() && <DesktopBridge />}
        {enabled('schedule') && <ScheduleReminders />}
        {enabled('market') && <MarketAlerts />}
        {enabled('collect') && <CollectHost />}
      </Suspense>
      <PanelOpenWarningsModal />
      <NotificationCenter />
      <LaterDrawer />
      <Suspense fallback={null}>{enabled('market') && <MarketDetailHost />}</Suspense>
      <AppShell>
        <HomeModule active={module === 'home'} />
        {isDisabledBuiltin && <ModuleDisabled moduleId={module} />}
        {/* Builtin modules mount on first visit and stay mounted afterwards (useLazyVisitMount). */}
        {BUILTIN_PAGE_ORDER.filter((id) => modulePageEnabled(id, enabled) && shouldMount(id)).map((id) => {
          const Page = BUILTIN_PAGES[id]!
          return (
            <Suspense key={id} fallback={module === id ? <ModuleLoading /> : null}>
              <Page active={module === id} />
              <ModuleMountedSignal id={id} />
            </Suspense>
          )
        })}
        {connectors
          .filter((c) => c.enabled && c.id !== 'tailscale' && visited[c.id] && CONNECTOR_MODULES[c.id])
          .map((c) => {
            const Comp = CONNECTOR_MODULES[c.id].component
            return (
              <Suspense key={c.id} fallback={null}>
                <Comp active={module === c.id} />
              </Suspense>
            )
          })}
        <PluginPages module={module} />
      </AppShell>
      {cmdPresenceMounted && (
        <Suspense fallback={null}>
          <CommandPalette
            open={cmdOpen}
            module={module}
            commands={commands}
            searches={searches}
            moduleLabels={moduleLabels}
            onClose={() => setCmdOpen(false)}
            onRun={(it) => {
              if (it.module !== module) setModule(it.module)
              it.run()
            }}
          />
        </Suspense>
      )}
    </>
  )
}

/** Re-fetches module manifests when a connector's state changes (pushed over the live stream). */
function ManifestSync({ onChange }: { onChange: () => void }) {
  useLiveEvent((m) => {
    if (m.type === 'connector.status' || m.type === 'connector.service' || m.type === 'reset') onChange()
  })
  return null
}

/** Panel shell: authentication, module switching, toasts, confirmations, ⌘K palette. */
export default function App() {
  const [module, setModuleState] = useState<ModuleId>(initialModule)
  const setModule = useCallback((target: ModuleId) => {
    const m = canonicalModule(target)
    setModuleState(m)
    try {
      localStorage.setItem('dashbord_module', m)
    } catch {
      // ignore
    }
  }, [])

  const { theme, resolvedTheme, setTheme, cycleTheme } = useThemeController()
  const pwa = usePwaInstall()

  const [sidebarCollapsed, setSidebarCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem('dashbord_sidebar_collapsed') === '1'
    } catch {
      return false
    }
  })
  // Narrow windows: the panel becomes a floating overlay with its own open state, so the saved
  // wide-window preference (dashbord_sidebar_collapsed) is left alone.
  const compactLayout = useMediaQuery(COMPACT_QUERY)
  const mobileLayout = useMediaQuery(MOBILE_QUERY)
  const [compactPanelOpen, setCompactPanelOpen] = useState(false)
  useEffect(() => {
    setCompactPanelOpen(false)
  }, [compactLayout, module])
  useEffect(() => {
    if (!compactLayout) return
    const close = () => setCompactPanelOpen(false)
    window.addEventListener(LOCATION_EVENT, close)
    window.addEventListener('hashchange', close)
    return () => {
      window.removeEventListener(LOCATION_EVENT, close)
      window.removeEventListener('hashchange', close)
    }
  }, [compactLayout])
  const effectiveCollapsed = compactLayout ? !compactPanelOpen : sidebarCollapsed

  const closeSidebar = useCallback(() => {
    if (compactLayout) setCompactPanelOpen(false)
  }, [compactLayout])

  const toggleSidebar = useCallback(() => {
    if (compactLayout) {
      setCompactPanelOpen((o) => !o)
      return
    }
    setSidebarCollapsed((prev) => {
      const next = !prev
      try {
        localStorage.setItem('dashbord_sidebar_collapsed', next ? '1' : '0')
      } catch {
        // ignore
      }
      return next
    })
  }, [compactLayout])

  // Auth & panel settings
  const [authStatus, setAuthStatus] = useState<AuthStatus | null>(null)
  const [authChecked, setAuthChecked] = useState(false)
  const [loginPwd, setLoginPwd] = useState('')
  const [loggingIn, setLoggingIn] = useState(false)
  const [loginErr, setLoginErr] = useState('')
  const [panelSettingsOpen, setPanelSettingsOpen] = useState(false)
  const [panelSettingsTab, setPanelSettingsTab] = useState<PanelSettingsTab>('general')
  const [panelSettingsFocus, setPanelSettingsFocus] = useState<string>('')
  const [panelSettingsLoaded, setPanelSettingsLoaded] = useState(false)
  useEffect(() => {
    if (panelSettingsOpen) setPanelSettingsLoaded(true)
  }, [panelSettingsOpen])
  const [connectorsOpen, setConnectorsOpen] = useState<{ focus?: string } | null>(null)

  // Module manifests: which connector modules exist and are enabled (polled for health dots).
  const [connectors, setConnectors] = useState<ModuleManifest[]>([])
  const [manifestsLoaded, setManifestsLoaded] = useState(false)
  const refreshModules = useCallback(async () => {
    try {
      const res = await api<{ manifests?: ModuleManifest[] }>('/api/modules')
      setConnectors((res.manifests || []).filter((m) => m.kind === 'connector'))
      setManifestsLoaded(true)
    } catch {
      // keep the previous list (e.g. session expired; the lock screen takes over)
    }
  }, [])
  // Connector modules mount on first visit and then stay mounted, like the builtin modules.
  const [visited, setVisited] = useState<Record<string, boolean>>({})
  useEffect(() => {
    if (CONNECTOR_MODULES[module]) setVisited((v) => (v[module] ? v : { ...v, [module]: true }))
  }, [module])

  const refreshAuth = useCallback(async () => {
    try {
      const st = await api<AuthStatus>('/api/auth/status')
      setAuthStatus(st)
      return st
    } catch {
      return null
    } finally {
      setAuthChecked(true)
    }
  }, [])

  useEffect(() => {
    refreshAuth()
  }, [refreshAuth])

  useEffect(() => {
    if (authStatus?.app_name && authStatus.app_name !== 'Dashbord') {
      document.title = `${authStatus.app_name} — 模块化宿主架构预览`
    }
  }, [authStatus?.app_name])

  // Any request that finds the session gone (api() fires AUTH_LOST_EVENT) re-checks auth once, so
  // the lock screen replaces a burst of 401 error toasts.
  useEffect(() => {
    let last = 0
    const onLost = () => {
      const now = Date.now()
      if (now - last < 3000) return
      last = now
      refreshAuth()
    }
    window.addEventListener(AUTH_LOST_EVENT, onLost)
    return () => window.removeEventListener(AUTH_LOST_EVENT, onLost)
  }, [refreshAuth])

  const unlocked = authChecked && !(authStatus?.auth_required && !authStatus.authenticated)
  useEffect(() => {
    if (!unlocked) return
    // Connector changes arrive over the live stream (ManifestSync); this is only a fallback.
    return startPolling(refreshModules, 120000)
  }, [unlocked, refreshModules])

  // A connector module that is not enabled, a plugin page that is not installed / enabled, or an
  // unknown module falls back to the workbench home — only once both lists have loaded, so a first
  // load of "#<plugin-id>/…" is not bounced before GET /api/plugins answers.
  // Builtin modules stay on their route even when disabled so ModuleDisabled placeholder is shown.
  const pluginsState = usePlugins()
  useEffect(() => {
    if (ALL_BUILTIN_IDS.includes(module)) return
    if (!manifestsLoaded) return
    if (connectors.some((c) => c.id === module && c.enabled)) return
    if ((!pluginsState.loaded || !pluginsState.connectorsLoaded) && !CONNECTOR_MODULES[module]) return
    if (pagePlugins(pluginsState).some((p) => p.id === module)) return
    setModuleState('home')
  }, [manifestsLoaded, connectors, module, pluginsState])

  // Follow manual hash edits / links such as "#local/services" or legacy "#hosts".
  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module) setModuleState(h.module)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  // Handle notification / alert links that target shell-level dialogs (panel settings / sync / connectors).
  useEffect(() => {
    const onOpenPanel = (e: Event) => {
      const req = (e as CustomEvent<OpenPanelRequest>).detail
      if (!req) return
      if (req.kind === 'settings') {
        const validTabs: PanelSettingsTab[] = ['general', 'features', 'sync', 'desktop', 'ai', 'git', 'ssh-keys', 'cloudflare']
        setPanelSettingsTab(validTabs.includes(req.tab as PanelSettingsTab) ? (req.tab as PanelSettingsTab) : 'general')
        setPanelSettingsFocus(req.ref || '')
        setPanelSettingsOpen(true)
      } else if (req.kind === 'connectors') {
        setConnectorsOpen({ focus: req.ref })
      }
    }
    window.addEventListener(OPEN_PANEL_EVENT, onOpenPanel)
    return () => window.removeEventListener(OPEN_PANEL_EVENT, onOpenPanel)
  }, [])

  // Toasts & confirm
  const [toasts, setToasts] = useState<ToastItem[]>([])
  const toastSeqRef = useRef(1)
  // Auto-dismiss timers; hovering the toast stack pauses them so a long error can be read to the end.
  const toastTimers = useRef(new Map<number, { timer?: ReturnType<typeof setTimeout>; due: number; left: number }>())
  const toastsPaused = useRef(false)
  const dismissToast = useCallback((id: number) => {
    const t = toastTimers.current.get(id)
    if (t?.timer) clearTimeout(t.timer)
    toastTimers.current.delete(id)
    setToasts((prev) => prev.map((t) => (t.id === id ? { ...t, leaving: true } : t)))
    setTimeout(() => setToasts((prev) => prev.filter((t) => t.id !== id)), TOAST_EXIT_MS)
  }, [])
  const armToast = useCallback(
    (id: number, ms: number) => {
      const entry = { due: Date.now() + ms, left: ms, timer: undefined as ReturnType<typeof setTimeout> | undefined }
      if (!toastsPaused.current) entry.timer = setTimeout(() => dismissToast(id), ms)
      toastTimers.current.set(id, entry)
    },
    [dismissToast],
  )
  const pauseToasts = useCallback(() => {
    toastsPaused.current = true
    for (const t of toastTimers.current.values()) {
      if (t.timer) clearTimeout(t.timer)
      t.timer = undefined
      t.left = Math.max(0, t.due - Date.now())
    }
  }, [])
  const resumeToasts = useCallback(() => {
    toastsPaused.current = false
    for (const [id, t] of toastTimers.current) {
      const ms = Math.max(t.left, 1500) // leave a moment after the pointer moves away
      t.due = Date.now() + ms
      t.timer = setTimeout(() => dismissToast(id), ms)
    }
  }, [dismissToast])
  useEffect(() => {
    // The stack unmounts when its last toast is closed under the pointer, without a mouseleave.
    if (toasts.length === 0) toastsPaused.current = false
  }, [toasts.length])
  const notify = useCallback(
    (msg: string, opts: boolean | NotifyOptions = false) => {
      const o: NotifyOptions = typeof opts === 'boolean' ? { isError: opts } : opts || {}
      const isError = Boolean(o.isError)
      const id = toastSeqRef.current++
      const duration = o.duration ?? toastDuration(msg, isError)
      setToasts((prev) => [
        ...prev.filter((t) => !t.leaving).slice(-3),
        { id, msg, isError, duration, link: o.link, actionLabel: o.actionLabel, onClick: o.onClick, buttons: o.buttons },
      ])
      armToast(id, duration)
    },
    [armToast],
  )
  const [confirmState, setConfirmState] = useState<ConfirmState | null>(null)
  // @workbench/ui's form guard (Dialog / Drawer "discard edits?") asks through the shell's confirm dialog.
  const discardConfirm = useCallback<DiscardConfirm>(
    (o) => new Promise((resolve) => setConfirmState({ ...o, onConfirm: () => resolve(true), onCancel: () => resolve(false) })),
    [],
  )
  const [drawerState, setDrawerState] = useState<HostDrawerState | null>(null)
  useEffect(() => {
    registerShellUIDelegate({ setConfirm: setConfirmState, setDrawer: setDrawerState, notify })
    return () => registerShellUIDelegate(null)
  }, [notify])
  const hostUI = useMemo<HostUIApi>(
    () => ({
      confirm: hostConfirm,
      openDrawer: hostOpenReactDrawer,
      toast: hostToast,
    }),
    [],
  )

  // ⌘K palette registry
  const [cmdOpen, setCmdOpen] = useState(false)
  const cmdPresence = usePresence(cmdOpen, 140)
  const [commandMap, setCommandMap] = useState<Partial<Record<ModuleId, CommandItem[]>>>({})
  const [searchMap, setSearchMap] = useState<Partial<Record<ModuleId, CommandSearch>>>({})
  const registerCommands = useCallback((m: ModuleId, items: CommandItem[]) => {
    setCommandMap((prev) => ({ ...prev, [m]: items }))
  }, [])
  const registerSearch = useCallback((m: ModuleId, fn: CommandSearch | null) => {
    setSearchMap((prev) => {
      const next = { ...prev }
      if (fn) next[m] = fn
      else delete next[m]
      return next
    })
  }, [])
  const openPanelSettings = useCallback((tab?: PanelSettingsTab) => {
    setPanelSettingsTab(tab || 'general')
    setPanelSettingsOpen(true)
  }, [])

  const themeCommands = useMemo<CommandItem[]>(
    () => [
      {
        id: 'open-general-settings',
        category: '面板设置',
        title: '常规与本机设置（口令 / 开机自启 / sudo）',
        sub: '外观主题、访问口令、开机自启与本机提权密码',
        icon: Settings,
        module,
        run: () => openPanelSettings('general'),
      },
      {
        id: 'open-ai-settings',
        category: '面板设置',
        title: 'AI 模型配置（全局共享）',
        sub: '模型服务、API Key、思考力度与代理设置',
        icon: Sparkles,
        module,
        run: () => openPanelSettings('ai'),
      },
      {
        id: 'open-git-settings',
        category: '面板设置',
        title: 'GitHub 与 Git 平台账号',
        sub: '默认 GitHub 凭据及自建 GitLab / Gitea 账号',
        icon: GitBranch,
        module,
        run: () => openPanelSettings('git'),
      },
      {
        id: 'open-ssh-keys-settings',
        category: '面板设置',
        title: 'SSH 密钥库（主机与 Git 共用）',
        sub: '托管 SSH 私钥增删改查与指纹管理',
        icon: KeyRound,
        module,
        run: () => openPanelSettings('ssh-keys'),
      },
      {
        id: 'open-cloudflare-settings',
        category: '面板设置',
        title: 'Cloudflare DNS 凭据与默认域名',
        sub: '部署 Caddy / Headscale 与 FRP 泛解析共用',
        icon: Globe,
        module,
        run: () => openPanelSettings('cloudflare'),
      },
      {
        id: 'open-features-settings',
        category: '面板设置',
        title: '功能模块开关（本机）',
        sub: '按设备启用或停用内置模块',
        icon: Blocks,
        module,
        run: () => openPanelSettings('features'),
      },
      {
        id: 'open-sync-settings',
        category: '面板设置',
        title: '同步与备份设置（R2 / 恢复中心）',
        sub: '多端加密同步、模块选择、空间配额与快照回滚',
        icon: Cloud,
        module,
        run: () => openPanelSettings('sync'),
      },
      {
        id: 'open-token-settings',
        category: '面板设置',
        title: '接入令牌（推送源 / 浏览器扩展）',
        sub: '外部程序推送文章、浏览器扩展收藏所用的令牌',
        keywords: ['token', 'api', 'push', 'webhook', '令牌', '推送', '接口', '扩展'],
        icon: Webhook,
        module,
        run: () => openPanelSettings('tokens'),
      },
      ...(!isDesktop() && !pwa.standalone && pwa.canInstall
        ? [
            {
              id: 'install-desktop-pwa',
              category: '面板设置',
              title: '安装为桌面应用（PWA）',
              sub: '复用当前浏览器以独立无地址栏窗口运行',
              keywords: ['pwa', 'install', 'desktop', 'app', '桌面', '安装', '独立窗口'],
              icon: Monitor,
              module,
              run: () => {
                void promptPwaInstall().then((outcome) => {
                  if (outcome === 'accepted') notify('已安装为桌面应用（PWA），可从系统应用启动器或程序坞打开')
                })
              },
            } satisfies CommandItem,
          ]
        : []),
      { id: 'theme-system', category: '外观主题', title: '外观：跟随系统', sub: theme === 'system' ? '当前' : '自动切换浅色/深色', icon: Monitor, module, run: () => setTheme('system') },
      { id: 'theme-light', category: '外观主题', title: '外观：浅色模式', sub: theme === 'light' ? '当前' : '清透冷白', icon: Sun, module, run: () => setTheme('light') },
      { id: 'theme-dark', category: '外观主题', title: '外观：深色模式', sub: theme === 'dark' ? '当前' : '深石墨灰', icon: Moon, module, run: () => setTheme('dark') },
    ],
    [theme, setTheme, module, openPanelSettings, pwa.standalone, pwa.canInstall, notify],
  )

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        // In a web terminal Ctrl+K belongs to the shell (kill to end of line); ⌘K on macOS does not clash.
        if (!e.metaKey && (e.target as Element | null)?.closest?.('.xterm')) return
        e.preventDefault()
        setCmdOpen((v) => !v)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  const [terms, setTerms] = useState<TermSession[]>([])
  const [activeTerm, setActiveTerm] = useState<string | null>(null)
  const termCmdSeqRef = useRef(1)
  const openTerminal = useCallback((host: Host, opts?: { cwd?: string; label?: string; command?: string }) => {
    const key = `${host.id}|${opts?.cwd || ''}`
    const pendingCommand = opts?.command ? { text: opts.command, seq: termCmdSeqRef.current++ } : undefined
    setTerms((list) => {
      const idx = list.findIndex((t) => t.key === key)
      if (idx === -1) {
        return [...list, { key, host, cwd: opts?.cwd, label: opts?.label, pendingCommand }]
      }
      if (!pendingCommand) return list
      const next = [...list]
      next[idx] = { ...next[idx], host, pendingCommand }
      return next
    })
    setActiveTerm(key)
  }, [])
  const closeTerminal = useCallback((key: string) => {
    setTerms((list) => list.filter((t) => t.key !== key))
    setActiveTerm((k) => (k === key ? null : k))
  }, [])
  const minimizeTerminal = useCallback(() => setActiveTerm(null), [])

  const shell = useMemo<ShellApi>(
    () => ({
      module,
      setModule,
      notify,
      confirm: setConfirmState,
      ui: hostUI,
      openPalette: () => setCmdOpen(true),
      openPanelSettings,
      authStatus,
      refreshAuth: () => {
        refreshAuth()
      },
      sidebarCollapsed: effectiveCollapsed,
      toggleSidebar,
      closeSidebar,
      compactLayout,
      mobileLayout,
      theme,
      resolvedTheme,
      setTheme,
      cycleTheme,
      registerCommands,
      registerSearch,
      connectors,
      refreshModules: () => {
        refreshModules()
      },
      openConnectors: (id?: string) => setConnectorsOpen({ focus: id }),
      openTerminal,
    }),
    [module, setModule, notify, hostUI, authStatus, refreshAuth, effectiveCollapsed, toggleSidebar, closeSidebar, compactLayout, mobileLayout, theme, resolvedTheme, setTheme, cycleTheme, registerCommands, registerSearch, connectors, refreshModules, openTerminal, openPanelSettings],
  )

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    setLoggingIn(true)
    setLoginErr('')
    try {
      await api('/api/auth/login', { method: 'POST', body: JSON.stringify({ password: loginPwd }) })
      setLoginPwd('')
      const wasSetup = Boolean(authStatus?.setup_required)
      await refreshAuth()
      // First login on a fresh server: go straight to setting the panel password.
      if (wasSetup) openLink({ module: 'settings', tab: 'general', ref: 'panel-password' })
    } catch (err: any) {
      setLoginErr(err.message || '口令验证失败')
    } finally {
      setLoggingIn(false)
    }
  }

  if (!authChecked) {
    return (
      <div data-tauri-drag-region className="flex h-[100dvh] w-full items-center justify-center bg-canvas text-muted">
        <Loader2 className="h-5 w-5 animate-spin" />
      </div>
    )
  }

  // Lock screen when authentication is required and the session is unauthenticated
  if (authStatus?.auth_required && !authStatus.authenticated) {
    return (
      <div data-tauri-drag-region className="ui-page-canvas flex h-[100dvh] w-full items-center justify-center overflow-y-auto p-4 pb-[calc(1rem+env(safe-area-inset-bottom))] pt-[calc(1rem+env(safe-area-inset-top))]">
        <form data-no-drag onSubmit={handleLogin} className="ui-enter ui-glass-menu w-full max-w-[376px] rounded-2xl border border-hairline p-5 shadow-2xl sm:p-7">
          <div className="mb-6 flex items-center gap-3.5">
            <Logo size={40} className="shrink-0 shadow-sm" />
            <div>
              <div className="text-[16px] font-semibold tracking-[-0.015em] text-ink">{authStatus.setup_required ? `初始化 ${authStatus.app_name || 'Dashbord'}` : `${authStatus.app_name || 'Dashbord'} 已锁定`}</div>
              <div className="text-[12px] text-muted">{authStatus.setup_required ? '首次访问，请输入服务器日志中的初始化令牌' : '输入面板访问口令以继续'}</div>
            </div>
          </div>
          <label className="ui-label" htmlFor="login-pwd">
            {authStatus.setup_required ? '初始化令牌' : '访问口令'}
          </label>
          {authStatus.setup_required && (
            <p className="mb-2 text-[12px] leading-relaxed text-muted">
              在服务器上运行 <code className="rounded bg-canvas px-1 py-0.5 font-mono text-[11px]">journalctl -u dashbord | grep 初始化令牌</code> 查看。登录后请立即设置访问口令，令牌随即失效。
            </p>
          )}
          <div className="relative">
            <Lock className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
            <input
              id="login-pwd"
              autoFocus
              required
              type="password"
              value={loginPwd}
              onChange={(e) => setLoginPwd(e.target.value)}
              aria-invalid={Boolean(loginErr)}
              className="ui-input pl-8"
            />
          </div>
          <div className="mt-1.5 min-h-[18px] text-[12px] text-tone-error" role="alert">
            {loginErr}
          </div>
          <button type="submit" disabled={loggingIn || !loginPwd.trim()} className="ui-btn ui-btn-primary ui-btn-lg mt-3 w-full">
            {loggingIn && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            解锁
          </button>
        </form>
      </div>
    )
  }

  return (
    <ShellContext.Provider value={shell}>
      <UIConfirmProvider confirm={discardConfirm}>
      <AudioPlayerProvider>
      <VideoPlayerProvider>
      <LiveProvider onAuthLost={refreshAuth}>
      <FeaturesProvider>
      <ViewLaterProvider>
      <WorkbenchScheduleHost>
        <ManifestSync onChange={refreshModules} />
        <PluginRuntimeBridge />
        <BuiltinSlotBridge />
        <ProjectsCapabilityHost />
        <ErrorToasts />
        <SyncAlerts />
        <LegacyOutboxDrain />
        <EnabledShellBody
          module={module}
          setModule={setModule}
          connectors={connectors}
          visited={visited}
          cmdPresenceMounted={cmdPresence.mounted}
          cmdOpen={cmdOpen}
          setCmdOpen={setCmdOpen}
          commandMap={commandMap}
          searchMap={searchMap}
          themeCommands={themeCommands}
        />
        <RightDockHost />

        {toasts.length > 0 && (
          <div
            className="ui-toast-stack pointer-events-none fixed bottom-[calc(var(--mobile-nav-h,0px)+var(--ticker-h,0px)+var(--corner-dock-h,0px)+var(--video-dock-h,0px)+1rem)] right-[calc(var(--right-dock-w,0px)+0.75rem)] z-[80] flex w-[388px] max-w-[calc(100vw-1.5rem)] flex-col items-end gap-2.5 sm:bottom-[calc(var(--ticker-h,0px)+var(--corner-dock-h,0px)+var(--video-dock-h,0px)+1.25rem)] sm:right-[calc(var(--right-dock-w,0px)+1.25rem)] sm:max-w-[calc(100vw-2.5rem)]"
            role="status"
            aria-live="polite"
            onMouseEnter={pauseToasts}
            onMouseLeave={resumeToasts}
          >
            {toasts.map((t) => {
              const clickable = Boolean(t.link || t.onClick)
              const activate = () => {
                if (!clickable) return
                dismissToast(t.id)
                if (t.onClick) t.onClick()
                else if (t.link) openLink(t.link)
              }
              return (
                <div
                  key={t.id}
                  data-state={t.leaving ? 'closed' : 'open'}
                  style={{ ['--toast-ms' as any]: `${t.duration}ms` }}
                  role={clickable ? 'button' : undefined}
                  tabIndex={clickable ? 0 : undefined}
                  onClick={clickable ? activate : undefined}
                  onKeyDown={
                    clickable
                      ? (e) => {
                          if (e.key === 'Enter' || e.key === ' ') {
                            e.preventDefault()
                            activate()
                          }
                        }
                      : undefined
                  }
                  className={`ui-toast ui-glass-menu pointer-events-auto relative flex w-full items-start gap-2.5 overflow-hidden rounded-xl border border-hairline py-3 pl-3.5 pr-2.5 text-[13px] text-ink shadow-xl ${
                    clickable ? 'group cursor-pointer transition-colors hover:border-hairline-strong hover:bg-canvas' : ''
                  }`}
                >
                  <span className={`mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-full ${t.isError ? 'bg-tone-error-soft text-tone-error' : 'bg-tone-ok-soft text-tone-ok'}`}>
                    {t.isError ? <AlertCircle className="h-3.5 w-3.5" /> : <CheckCircle2 className="h-3.5 w-3.5" />}
                  </span>
                  <div className="min-w-0 flex-1">
                    <span className="block break-words leading-[1.45]">{t.msg}</span>
                    {clickable && (
                      <span className="mt-1 inline-flex items-center gap-0.5 text-[11.5px] font-medium text-primary group-hover:underline">
                        {t.actionLabel || '前往查看'}
                        <ArrowUpRight className="h-3 w-3" />
                      </span>
                    )}
                    {t.buttons && (
                      <div className="mt-2 flex flex-wrap gap-1.5">
                        {t.buttons.map((b) => (
                          <button
                            key={b.label}
                            type="button"
                            className="ui-btn ui-btn-sm"
                            onClick={(e) => {
                              e.stopPropagation()
                              dismissToast(t.id)
                              b.onClick()
                            }}
                            onKeyDown={(e) => e.stopPropagation()}
                          >
                            {b.label}
                          </button>
                        ))}
                      </div>
                    )}
                  </div>
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation()
                      dismissToast(t.id)
                    }}
                    aria-label="关闭提示"
                    className="ui-icon-btn -my-1 h-6 w-6 shrink-0"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                  <span
                    aria-hidden
                    className={`ui-toast-bar pointer-events-none absolute inset-x-0 bottom-0 h-[2px] opacity-65 ${t.isError ? 'bg-tone-error-bright' : 'bg-tone-ok-bright'}`}
                  />
                </div>
              )
            })}
          </div>
        )}

        {/* Mounted from the first open on (lazy chunk), then kept so its close animation still plays. */}
        {(panelSettingsOpen || panelSettingsLoaded) && (
          <Suspense fallback={null}>
            <PanelSettingsModal
              open={panelSettingsOpen}
              initialTab={panelSettingsTab}
              focusAction={panelSettingsFocus}
              onFocusHandled={() => setPanelSettingsFocus('')}
              authStatus={authStatus}
              onClose={() => {
                setPanelSettingsOpen(false)
                setPanelSettingsTab('general')
                setPanelSettingsFocus('')
              }}
              onUpdated={refreshAuth}
              onNotify={notify}
            />
          </Suspense>
        )}

        {connectorsOpen && (
          <Suspense fallback={null}>
            <ConnectorsModal
              focus={connectorsOpen.focus}
              onClose={() => setConnectorsOpen(null)}
              onChanged={refreshModules}
              onNotify={notify}
            />
          </Suspense>
        )}

        <CornerDock>
          {terms.length > 0 && (
            <Suspense fallback={null}>
              <TerminalDock
                sessions={terms}
                activeKey={activeTerm}
                onActivate={setActiveTerm}
                onMinimize={minimizeTerminal}
                onClose={closeTerminal}
                inlineChips
              />
            </Suspense>
          )}
          <AudioFloatingDock />
          <ListenDock />
        </CornerDock>

        <VideoFloatingDock />

        <HostDrawer state={drawerState} onClose={() => setDrawerState(null)} />
        <ConfirmModal state={confirmState} onClose={() => setConfirmState(null)} />
      </WorkbenchScheduleHost>
      </ViewLaterProvider>
      </FeaturesProvider>
      </LiveProvider>
      </VideoPlayerProvider>
      </AudioPlayerProvider>
      </UIConfirmProvider>
    </ShellContext.Provider>
  )
}
