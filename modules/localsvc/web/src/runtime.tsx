import type { ComponentType } from 'react'
import { shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The 本机服务 (localsvc) module's view of the shell (module contract v2,
 * docs/plans/shell-convergence.md C4): shell services come from @workbench/shell / @workbench/ui
 * under the names the module's code uses. Quick expose (frp) is an integration
 * (configureLocalIntegrations).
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

// ---------------------------------------------------------------- integrations

export interface LocalIntegrations {
  /** 暴露到公网 through frp (the 组网 module). */
  QuickExposeModal?: ComponentType<any>
}

const integ: LocalIntegrations = {}

export function configureLocalIntegrations(patch: LocalIntegrations) {
  Object.assign(integ, patch)
}

export function QuickExposeModal(props: any) {
  const C = integ.QuickExposeModal
  return C ? <C {...props} /> : null
}
