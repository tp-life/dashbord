import { useCallback } from 'react'
import { shellApi, useCapabilityAvailable, type ShellApiInit } from '@workbench/shell'
import type { FrpFrontendCapabilities } from '@workbench-modules/frp/contract'
import { getLocalContext } from './setup'

/*
 * The 本机服务 (localsvc) module's view of the shell (module contract v2,
 * docs/plans/shell-convergence.md C4): shell services come from @workbench/shell / @workbench/ui
 * under the names the module's code uses. Quick expose goes through frp's frp.quick_expose.v1.
 */

export * from './hostTypes'
export {
  Card,
  Dialog,
  EmptyState,
  EnvVarsEditor,
  Field,
  LazyMount,
  Notice,
  Page,
  PageHeader,
  Pill,
  RowMenu,
  SearchField,
  Segmented,
  StatGrid,
  StatTile,
  StatusDot,
  Toolbar,
  formatBytes,
  formatTime,
  useEscape,
  useFocusTrap,
  useFormGuard,
  useSamples,
} from '@workbench/ui'
export {
  CapabilityUnavailable,
  PathPickButton,
  modKey,
  moduleSettingsTab,
  openRefEvent,
  startPolling,
  useCapability,
  useFeatures,
  useHostLabel,
  useRegisterShellCommands as useRegisterCommands,
  useRegisterShellSearch as useRegisterSearch,
  useSettingsChanged,
  useShellChrome as useShell,
  wsUrl,
} from '@workbench/shell'

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}

/** Capabilities the module checks (host feature probes). */
export const CAP = { localServices: 'local.services' } as const

// ---------------------------------------------------------------- 暴露到公网 (frp)

type QuickExpose = FrpFrontendCapabilities['frp.quick_expose.v1']

/** 暴露到公网 through frp.quick_expose.v1: available is false while frp is not installed or off. */
export function useQuickExpose(): { available: boolean; expose: (req: QuickExpose['req']) => Promise<QuickExpose['res']> } {
  const ctx = getLocalContext()
  const available = useCapabilityAvailable('frp.quick_expose.v1', ctx ?? undefined)
  const expose = useCallback(
    (req: QuickExpose['req']) =>
      ctx ? ctx.capabilities.call<QuickExpose['req'], QuickExpose['res']>('frp.quick_expose.v1', req).catch(() => ({ exposed: false })) : Promise.resolve({ exposed: false }),
    [ctx],
  )
  return { available: Boolean(ctx) && available, expose }
}
