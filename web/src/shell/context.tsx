import { createContext, useContext, useEffect, useRef } from 'react'
import type { ConfirmState } from '../components/ConfirmModal'
import type { AuthStatus, Host } from '../types'
import type { HostConfirmOptions, HostConfirmResult, HostToastOptions, HostUIApi } from './hostUI'
import type { UiLink } from './live'
import type { ResolvedTheme, ThemePreference } from './theme'

export type { HostConfirmOptions, HostConfirmResult, HostToastOptions, HostUIApi }

export interface NotifyOptions {
  isError?: boolean
  /** Destination opened when the user clicks the toast. */
  link?: UiLink
  /** Short cue shown on clickable toasts (default: "查看"). */
  actionLabel?: string
  /** Custom click handler (takes precedence over `link` if provided). */
  onClick?: () => void
  /** Extra buttons below the message; using one closes the toast. */
  buttons?: { label: string; onClick: () => void }[]
  /** How long the toast stays, in ms (default: by text length). */
  duration?: number
}

/** Tabs inside the global PanelSettingsModal. */
export type PanelSettingsTab =
  | 'general'
  | 'features'
  | 'sync'
  | 'desktop'
  | 'ai'
  | 'git'
  | 'ssh-keys'
  | 'cloudflare'
  | 'tokens'
  | 'data-collections'
  | ModuleSettingsTab
  | ExtensionSettingsTab

/** A module's own settings pane inside the settings center (see settings/modulePanes.tsx). */
export type ModuleSettingsTab = `module:${string}`

export const moduleSettingsTab = (id: string): ModuleSettingsTab => `module:${id}`

/** An enabled plugin or dynamic external connector's converged settings pane inside Settings Center. */
export type ExtensionSettingsTab = `ext:${string}`

export const extensionSettingsTab = (id: string): ExtensionSettingsTab => `ext:${id}`

/** Settings domains that broadcast in-window updates when saved inside PanelSettingsModal. */
export type GlobalSettingsDomain = 'ai' | 'git' | 'ssh-keys' | 'cloudflare' | 'sudo' | 'panel' | 'tokens' | 'data-collections' | ModuleSettingsTab | ExtensionSettingsTab

const SETTINGS_CHANGED_EVENT = 'dashbord:settings-changed'

/** Notify open module views that a global setting domain was updated. */
export function emitSettingsChanged(domain: GlobalSettingsDomain) {
  window.dispatchEvent(new CustomEvent<{ domain: GlobalSettingsDomain }>(SETTINGS_CHANGED_EVENT, { detail: { domain } }))
}

/** Subscribe to in-window global settings updates for one or more domains. */
export function useSettingsChanged(domains: GlobalSettingsDomain | GlobalSettingsDomain[], handler: () => void) {
  const ref = useRef(handler)
  ref.current = handler
  const key = Array.isArray(domains) ? domains.join(',') : domains
  useEffect(() => {
    const allowed = new Set(key.split(','))
    const onEv = (e: Event) => {
      const d = (e as CustomEvent<{ domain?: GlobalSettingsDomain }>).detail?.domain
      if (d && allowed.has(d)) ref.current()
    }
    window.addEventListener(SETTINGS_CHANGED_EVENT, onEv)
    return () => window.removeEventListener(SETTINGS_CHANGED_EVENT, onEv)
  }, [key])
}

/** Builtin modules are 'home' | 'deploy' | 'local'; connector modules use their integration ID (e.g. 'proxyd'). */
export type ModuleId = string

/** A module as reported by GET /api/modules (manifests). */
export interface ModuleManifest {
  id: string
  title: string
  description?: string
  kind: 'builtin' | 'connector' | 'system'
  enabled: boolean
  state?: 'ok' | 'error' | 'unknown' | 'disabled'
  message?: string
}

export interface CommandItem {
  id: string
  category: string
  title: string
  sub?: string
  /** Extra search terms (IDs, aliases, pinyin, group names) matched by the palette. */
  keywords?: string[]
  /** Optional right-side badge overriding the default cross-module tag. */
  badge?: string
  icon: any
  /** Module the command belongs to; the shell switches to it before running. */
  module: ModuleId
  run: () => void
}

export type CommandSearch = (query: string, signal: AbortSignal) => Promise<CommandItem[]>

export interface ShellApi {
  module: ModuleId
  setModule: (m: ModuleId) => void
  notify: (msg: string, opts?: boolean | NotifyOptions) => void
  confirm: (state: ConfirmState) => void
  /** Unified top-level UI delegation (`confirm`, `openDrawer`, `toast`). */
  ui: HostUIApi
  openPalette: () => void
  openPanelSettings: (tab?: PanelSettingsTab) => void
  authStatus: AuthStatus | null
  /** Re-check authentication (call when an API error says the session expired). */
  refreshAuth: () => void
  sidebarCollapsed: boolean
  toggleSidebar: () => void
  /** Closes the floating navigation drawer when in compact / mobile layout (no-op on wide desktop). */
  closeSidebar: () => void
  /**
   * Narrow window (< 1024px): the module panel floats over the content instead of taking width,
   * starts closed and closes again after navigating. sidebarCollapsed then reflects that overlay.
   */
  compactLayout: boolean
  /**
   * Phone / mobile viewport (< 768px): hides the permanent left rail into the slide-over drawer,
   * shows the mobile bottom navigation bar, and gives content full viewport width.
   */
  mobileLayout: boolean
  /** Theme preference (system / light / dark) and currently active resolved theme. */
  theme: ThemePreference
  resolvedTheme: ResolvedTheme
  setTheme: (next: ThemePreference) => void
  cycleTheme: () => void
  /** Replace the static command list contributed by a module. */
  registerCommands: (module: ModuleId, items: CommandItem[]) => void
  /** Register an async search source (queried when the palette input has ≥ 2 chars). */
  registerSearch: (module: ModuleId, fn: CommandSearch | null) => void
  /** Connector modules from the backend manifest (all, including disabled ones). */
  connectors: ModuleManifest[]
  /** Re-fetch module manifests (after enabling/disabling an integration). */
  refreshModules: () => void
  /** Open the external tools (connectors) settings dialog, optionally focused on one integration. */
  openConnectors: (id?: string) => void
  /** Open (or wake) an SSH terminal to a host; sessions survive module/tab switches and minimize to the corner. */
  openTerminal: (host: Host, opts?: { cwd?: string; label?: string; command?: string }) => void
}

export const ShellContext = createContext<ShellApi | null>(null)

export function useShell(): ShellApi {
  const ctx = useContext(ShellContext)
  if (!ctx) throw new Error('useShell must be used inside <ShellContext.Provider>')
  return ctx
}

/** Registers a module's palette commands, re-registering whenever `items` changes. */
export function useRegisterCommands(module: ModuleId, items: CommandItem[]) {
  const { registerCommands } = useShell()
  useEffect(() => {
    registerCommands(module, items)
  }, [module, items, registerCommands])
  useEffect(() => () => registerCommands(module, []), [module, registerCommands])
}

/** Registers an async search source; the latest `fn` is always used without re-registering. */
export function useRegisterSearch(module: ModuleId, fn: CommandSearch) {
  const { registerSearch } = useShell()
  const ref = useRef(fn)
  ref.current = fn
  useEffect(() => {
    registerSearch(module, (q, signal) => ref.current(q, signal))
    return () => registerSearch(module, null)
  }, [module, registerSearch])
}
