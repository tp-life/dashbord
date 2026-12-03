import { createContext, useContext, useEffect, useRef } from 'react'
import type { ConfirmState } from '../components/ConfirmModal'
import type { AuthStatus, Host } from '../types'
import type { UiLink } from './live'
import type { ResolvedTheme, ThemePreference } from './theme'

export interface NotifyOptions {
  isError?: boolean
  /** Destination opened when the user clicks the toast. */
  link?: UiLink
  /** Short cue shown on clickable toasts (default: "查看"). */
  actionLabel?: string
  /** Custom click handler (takes precedence over `link` if provided). */
  onClick?: () => void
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
  openPalette: () => void
  openPanelSettings: () => void
  authStatus: AuthStatus | null
  /** Re-check authentication (call when an API error says the session expired). */
  refreshAuth: () => void
  sidebarCollapsed: boolean
  toggleSidebar: () => void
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
