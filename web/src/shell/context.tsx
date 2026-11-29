import { createContext, useContext, useEffect, useRef } from 'react'
import type { ConfirmState } from '../components/ConfirmModal'
import type { AuthStatus } from '../types'

export type ModuleId = 'deploy' | 'local'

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
  notify: (msg: string, isError?: boolean) => void
  confirm: (state: ConfirmState) => void
  openPalette: () => void
  openPanelSettings: () => void
  authStatus: AuthStatus | null
  /** Re-check authentication (call when an API error says the session expired). */
  refreshAuth: () => void
  sidebarCollapsed: boolean
  toggleSidebar: () => void
  /** Replace the static command list contributed by a module. */
  registerCommands: (module: ModuleId, items: CommandItem[]) => void
  /** Register an async search source (queried when the palette input has ≥ 2 chars). */
  registerSearch: (module: ModuleId, fn: CommandSearch | null) => void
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
