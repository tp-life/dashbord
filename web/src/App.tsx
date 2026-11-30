import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { AlertCircle, CheckCircle2, Loader2, Lock, X } from 'lucide-react'
import { api } from './api'
import { ConfirmModal, type ConfirmState } from './components/ConfirmModal'
import { PanelSettingsModal } from './components/PanelSettingsModal'
import { DeployModule } from './modules/deploy/DeployModule'
import { LocalModule } from './modules/local/LocalModule'
import { ConnectorsModal } from './components/ConnectorsModal'
import { CONNECTOR_MODULES } from './modules/registry'
import { ShellContext, type CommandItem, type CommandSearch, type ModuleId, type ModuleManifest, type ShellApi } from './shell/context'
import { isKnownModule, readHash } from './shell/hash'
import { LiveProvider, useLiveEvent } from './shell/live'
import { HomeModule } from './workbench/HomeModule'
import { ErrorToasts, NotificationCenter } from './workbench/NotificationCenter'
import type { AuthStatus } from './types'

const CommandPalette = lazy(() => import('./shell/CommandPalette').then((m) => ({ default: m.CommandPalette })))

interface ToastItem {
  id: number
  msg: string
  isError?: boolean
}

function initialModule(): ModuleId {
  const h = readHash()
  if (h.module) return h.module
  try {
    const saved = localStorage.getItem('dashbord_module')
    if (saved && isKnownModule(saved)) return saved
  } catch {
    // ignore
  }
  return 'home'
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
  const setModule = useCallback((m: ModuleId) => {
    setModuleState(m)
    try {
      localStorage.setItem('dashbord_module', m)
    } catch {
      // ignore
    }
  }, [])

  const [sidebarCollapsed, setSidebarCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem('dashbord_sidebar_collapsed') === '1'
    } catch {
      return false
    }
  })
  const toggleSidebar = useCallback(() => {
    setSidebarCollapsed((prev) => {
      const next = !prev
      try {
        localStorage.setItem('dashbord_sidebar_collapsed', next ? '1' : '0')
      } catch {
        // ignore
      }
      return next
    })
  }, [])

  // Auth & panel settings
  const [authStatus, setAuthStatus] = useState<AuthStatus | null>(null)
  const [authChecked, setAuthChecked] = useState(false)
  const [loginPwd, setLoginPwd] = useState('')
  const [loggingIn, setLoggingIn] = useState(false)
  const [loginErr, setLoginErr] = useState('')
  const [panelSettingsOpen, setPanelSettingsOpen] = useState(false)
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

  const unlocked = authChecked && !(authStatus?.auth_required && !authStatus.authenticated)
  useEffect(() => {
    if (!unlocked) return
    refreshModules()
    // Connector changes arrive over the live stream (ManifestSync); this is only a fallback.
    const t = setInterval(refreshModules, 120000)
    return () => clearInterval(t)
  }, [unlocked, refreshModules])

  // A connector module that is not enabled (or unknown) falls back to the workbench home.
  useEffect(() => {
    if (!manifestsLoaded || module === 'home' || module === 'deploy' || module === 'local') return
    if (!connectors.some((c) => c.id === module && c.enabled)) setModuleState('home')
  }, [manifestsLoaded, connectors, module])

  // Follow manual hash edits / links such as "#local/services" or legacy "#hosts".
  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module) setModuleState(h.module)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  // Toasts & confirm
  const [toasts, setToasts] = useState<ToastItem[]>([])
  const toastSeqRef = useRef(1)
  const notify = useCallback((msg: string, isError = false) => {
    const id = toastSeqRef.current++
    setToasts((prev) => [...prev.slice(-3), { id, msg, isError }])
    setTimeout(() => setToasts((prev) => prev.filter((t) => t.id !== id)), 4500)
  }, [])
  const [confirmState, setConfirmState] = useState<ConfirmState | null>(null)

  // ⌘K palette registry
  const [cmdOpen, setCmdOpen] = useState(false)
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
  const commands = useMemo(() => Object.values(commandMap).flat() as CommandItem[], [commandMap])
  const searches = useMemo(() => Object.values(searchMap) as CommandSearch[], [searchMap])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setCmdOpen((v) => !v)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  const shell = useMemo<ShellApi>(
    () => ({
      module,
      setModule,
      notify,
      confirm: setConfirmState,
      openPalette: () => setCmdOpen(true),
      openPanelSettings: () => setPanelSettingsOpen(true),
      authStatus,
      refreshAuth: () => {
        refreshAuth()
      },
      sidebarCollapsed,
      toggleSidebar,
      registerCommands,
      registerSearch,
      connectors,
      refreshModules: () => {
        refreshModules()
      },
      openConnectors: (id?: string) => setConnectorsOpen({ focus: id }),
    }),
    [module, setModule, notify, authStatus, refreshAuth, sidebarCollapsed, toggleSidebar, registerCommands, registerSearch, connectors, refreshModules],
  )

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    setLoggingIn(true)
    setLoginErr('')
    try {
      await api('/api/auth/login', { method: 'POST', body: JSON.stringify({ password: loginPwd }) })
      setLoginPwd('')
      await refreshAuth()
    } catch (err: any) {
      setLoginErr(err.message || '口令验证失败')
    } finally {
      setLoggingIn(false)
    }
  }

  if (!authChecked) {
    return (
      <div className="flex h-screen w-screen items-center justify-center bg-slate-950 text-slate-500">
        <Loader2 className="h-5 w-5 animate-spin" />
      </div>
    )
  }

  // Lock screen when authentication is required and the session is unauthenticated
  if (authStatus?.auth_required && !authStatus.authenticated) {
    return (
      <div className="flex h-screen w-screen items-center justify-center bg-slate-950 p-4 text-slate-100">
        <form onSubmit={handleLogin} className="w-full max-w-sm space-y-4 rounded-2xl border border-slate-800 bg-slate-900 p-6 shadow-2xl">
          <div className="flex items-center gap-3">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-indigo-600 shadow-md">
              <Lock className="h-5 w-5 text-white" />
            </div>
            <div>
              <div className="text-base font-semibold text-slate-100">解锁 Dashbord 运维面板</div>
              <div className="text-xs text-slate-400">请输入面板访问口令以继续操作</div>
            </div>
          </div>
          <div>
            <input
              autoFocus
              required
              type="password"
              value={loginPwd}
              onChange={(e) => setLoginPwd(e.target.value)}
              placeholder="访问口令..."
              className="ui-input"
            />
            {loginErr && <div className="mt-1.5 text-xs text-rose-400">{loginErr}</div>}
          </div>
          <button
            type="submit"
            disabled={loggingIn || !loginPwd.trim()}
            className="flex h-9 w-full items-center justify-center gap-2 rounded-lg bg-indigo-600 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {loggingIn && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            验证并进入面板
          </button>
        </form>
      </div>
    )
  }

  return (
    <ShellContext.Provider value={shell}>
      <LiveProvider onAuthLost={refreshAuth}>
        <ManifestSync onChange={refreshModules} />
        <ErrorToasts />
        <NotificationCenter />
        <HomeModule active={module === 'home'} />
        {/* Builtin modules stay mounted so state survives switching and ⌘K can search across them. */}
        <DeployModule active={module === 'deploy'} />
        <LocalModule active={module === 'local'} />
        {connectors
          .filter((c) => c.enabled && visited[c.id] && CONNECTOR_MODULES[c.id])
          .map((c) => {
            const Comp = CONNECTOR_MODULES[c.id].component
            return (
              <Suspense
                key={c.id}
                fallback={
                  module === c.id ? (
                    <div className="flex h-screen w-screen items-center justify-center bg-slate-950 text-slate-500">
                      <Loader2 className="h-5 w-5 animate-spin" />
                    </div>
                  ) : null
                }
              >
                <Comp active={module === c.id} />
              </Suspense>
            )
          })}

        {toasts.length > 0 && (
          <div className="fixed bottom-5 right-5 z-[80] flex max-w-md flex-col gap-2">
            {toasts.map((t) => (
              <div
                key={t.id}
                className={`flex items-start gap-2.5 rounded-xl border px-4 py-3 text-xs font-medium shadow-2xl backdrop-blur-md ${
                  t.isError ? 'border-rose-500/40 bg-rose-950/95 text-rose-200' : 'border-emerald-500/40 bg-slate-900/95 text-emerald-200'
                }`}
              >
                {t.isError ? (
                  <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-rose-400" />
                ) : (
                  <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-emerald-400" />
                )}
                <span className="flex-1 leading-relaxed">{t.msg}</span>
                <button
                  type="button"
                  onClick={() => setToasts((prev) => prev.filter((x) => x.id !== t.id))}
                  className="shrink-0 rounded p-0.5 opacity-60 hover:opacity-100"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            ))}
          </div>
        )}

        {cmdOpen && (
          <Suspense fallback={null}>
            <CommandPalette
              open={cmdOpen}
              module={module}
              commands={commands}
              searches={searches}
              onClose={() => setCmdOpen(false)}
              onRun={(it) => {
                if (it.module !== module) setModule(it.module)
                it.run()
              }}
            />
          </Suspense>
        )}

        <PanelSettingsModal
          open={panelSettingsOpen}
          authStatus={authStatus}
          onClose={() => setPanelSettingsOpen(false)}
          onUpdated={refreshAuth}
          onNotify={notify}
        />

        {connectorsOpen && (
          <ConnectorsModal
            focus={connectorsOpen.focus}
            onClose={() => setConnectorsOpen(null)}
            onChanged={refreshModules}
            onNotify={notify}
          />
        )}

        <ConfirmModal state={confirmState} onClose={() => setConfirmState(null)} />
      </LiveProvider>
    </ShellContext.Provider>
  )
}
