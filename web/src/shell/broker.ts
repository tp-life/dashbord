import { useSlotActionEntries, useSlotCardEntries, useBrokerSnapshot, WorkbenchBrokerRuntime, type BrokerSnapshot } from '@workbench/shell'
import type { BrokerCapabilityStatus, BrokerSlotTopology } from '@workbench/sdk'

/*
 * The flagship's capability & slot broker is the kernel's WorkbenchBrokerRuntime (kernel v0.4 C3):
 * backend + local capabilities, action / card slots, lazy activation. This file keeps the
 * flagship's contribution shapes (plugin cards mount through PluginMount) and its hooks.
 */

export type CapabilityDescriptor = BrokerCapabilityStatus & { source?: 'backend' | 'frontend' }
export type SlotDescriptor = BrokerSlotTopology
export type BrokerTopologySnapshot = BrokerSnapshot

export interface FrontendActionContribution<TPayload = any> {
  id: string
  contributorId: string
  target: string
  label: string
  title?: string
  icon?: string
  when?: (payload: TPayload) => boolean
  run: (payload: TPayload) => void | Promise<void>
}

export interface FrontendCardContribution<TPayload = any> {
  id: string
  contributorId: string
  target: string
  title: string
  pluginId: string
  mount: (props: any) => (() => void) | void
  when?: (payload: TPayload) => boolean
}

export const shellBroker = new WorkbenchBrokerRuntime()

export function useBrokerTopology(): BrokerTopologySnapshot {
  return useBrokerSnapshot(shellBroker)
}

export function useSlotActions<TPayload = any>(slotId: string, payload?: TPayload): FrontendActionContribution<TPayload>[] {
  return useSlotActionEntries<FrontendActionContribution<TPayload>>(shellBroker, slotId, payload)
}

export function useSlotCards<TPayload = any>(slotId: string, payload?: TPayload): FrontendCardContribution<TPayload>[] {
  return useSlotCardEntries<FrontendCardContribution<TPayload>>(shellBroker, slotId, payload)
}
