import { useEffect, useSyncExternalStore } from 'react'
import { api } from '../api'

/*
 * Frontend Bidirectional Capability & Two-Tier Slot Broker (Phase 2).
 *
 * Unifies:
 * 1. Backend Go capabilities & slots (`GET /api/broker/v1/topology`, `POST /api/broker/v1/call`)
 * 2. Frontend/Plugin local capabilities (`provide(capabilityId, spec, handler)`)
 * 3. Level 1 Structured Action Slots (`contributeAction`) & Level 2 ShadowRoot Card Slots (`contributeCard`)
 * 4. Demand-driven lazy activation hooks (`onCapability:<id>`, `onSlot:<id>`) for Manifest v2 plugins.
 */

export interface CapabilityDescriptor {
  id: string
  title: string
  description?: string
  effect?: 'read' | 'write' | 'privileged'
  visibility?: 'public' | 'compiled_only'
  required_host_cap?: string
  permission_label?: string
  provider_id: string
  available: boolean
  call_count: number
  last_called_at?: string
  last_caller?: string
  consumers: string[]
  source?: 'backend' | 'frontend'
}

export interface SlotContributionRecord {
  contributor_id: string
  contribution: {
    target: string
    id: string
    label: string
    icon?: string
    kind?: string
  }
}

export interface SlotDescriptor {
  id: string
  title: string
  kind: 'action' | 'slash-command' | 'data-source' | 'card' | string
  description?: string
  owner_id: string
  owner_available: boolean
  contributions: SlotContributionRecord[]
}

export interface BrokerTopologySnapshot {
  loaded: boolean
  capabilities: CapabilityDescriptor[]
  slots: SlotDescriptor[]
  stats: {
    total_capabilities: number
    available_capabilities: number
    total_slots: number
    total_calls: number
  }
}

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

interface LocalCapEntry {
  providerId: string
  title: string
  description?: string
  effect: 'read' | 'write'
  callCount: number
  lastCalledAt?: string
  lastCaller?: string
  consumers: Set<string>
  handler: (input: any, meta: { callerId: string; signal: AbortSignal }) => Promise<any> | any
}

const MAX_CALL_DEPTH = 4

class ShellBroker {
  private backendCaps = new Map<string, CapabilityDescriptor>()
  private backendSlots = new Map<string, SlotDescriptor>()
  private localCaps = new Map<string, LocalCapEntry>()
  private actionsBySlot = new Map<string, FrontendActionContribution[]>()
  private cardsBySlot = new Map<string, FrontendCardContribution[]>()
  private listeners = new Set<() => void>()
  private loaded = false
  private inflight: Promise<void> | null = null
  private enabledCheck: (id: string) => boolean = () => true
  private wakeCapabilityHook: ((capId: string) => Promise<void>) | null = null
  private wakeSlotHook: ((slotId: string) => void) | null = null
  private snapCache: BrokerTopologySnapshot | null = null

  subscribe = (cb: () => void): (() => void) => {
    this.listeners.add(cb)
    return () => this.listeners.delete(cb)
  }

  private emit() {
    this.snapCache = null
    this.listeners.forEach((fn) => {
      try {
        fn()
      } catch (e) {
        console.error('[broker] listener error', e)
      }
    })
  }

  setModuleEnabledCheck(fn: (id: string) => boolean) {
    this.enabledCheck = fn
    this.emit()
  }

  setLazyWakeHooks(hooks: {
    onCapability: (capId: string) => Promise<void>
    onSlot: (slotId: string) => void
  }) {
    this.wakeCapabilityHook = hooks.onCapability
    this.wakeSlotHook = hooks.onSlot
  }

  isModuleEnabled(id: string): boolean {
    if (!id || id === 'shell' || id === 'broker') return true
    return this.enabledCheck(id)
  }

  async refreshTopology(): Promise<void> {
    if (this.inflight) return this.inflight
    this.inflight = api<{
      capabilities?: CapabilityDescriptor[]
      slots?: SlotDescriptor[]
    }>('/api/broker/v1/topology')
      .then((res) => {
        this.backendCaps.clear()
        for (const c of res.capabilities || []) {
          this.backendCaps.set(c.id, { ...c, source: 'backend' })
        }
        this.backendSlots.clear()
        for (const s of res.slots || []) {
          this.backendSlots.set(s.id, s)
        }
        this.loaded = true
        this.emit()
      })
      .catch(() => {
        if (!this.loaded) {
          this.loaded = true
          this.emit()
        }
      })
      .finally(() => {
        this.inflight = null
      })
    return this.inflight
  }

  provide(
    providerId: string,
    spec: { id: string; title?: string; description?: string; effect?: 'read' | 'write' },
    handler: (input: any, meta: { callerId: string; signal: AbortSignal }) => Promise<any> | any,
  ): () => void {
    if (!spec.id.startsWith(`${providerId}.`)) {
      throw new Error(`ERR_CAPABILITY_NAMESPACE: 能力 ${spec.id} 必须以提供方前缀 ${providerId}. 开头`)
    }
    const backendOwner = this.backendCaps.get(spec.id)
    if (backendOwner && backendOwner.provider_id && backendOwner.provider_id !== providerId) {
      throw new Error(`ERR_CAPABILITY_SHADOW: 能力 ${spec.id} 已由后端模块 ${backendOwner.provider_id} 持有`)
    }
    const prev = this.localCaps.get(spec.id)
    if (prev && prev.providerId !== providerId) {
      throw new Error(`ERR_CAPABILITY_SHADOW: 能力 ${spec.id} 已由模块 ${prev.providerId} 持有`)
    }
    this.localCaps.set(spec.id, {
      providerId,
      title: spec.title || spec.id,
      description: spec.description,
      effect: spec.effect || 'read',
      callCount: prev?.callCount || 0,
      lastCalledAt: prev?.lastCalledAt,
      lastCaller: prev?.lastCaller,
      consumers: prev?.consumers || new Set(),
      handler,
    })
    this.emit()
    return () => {
      const cur = this.localCaps.get(spec.id)
      if (cur && cur.providerId === providerId) {
        this.localCaps.delete(spec.id)
        this.emit()
      }
    }
  }

  isAvailable(capabilityId: string): boolean {
    const rem = this.backendCaps.get(capabilityId)
    if (rem) return Boolean(rem.available && this.isModuleEnabled(rem.provider_id))
    const loc = this.localCaps.get(capabilityId)
    if (loc && this.isModuleEnabled(loc.providerId)) return true
    return false
  }

  onAvailabilityChange(capabilityId: string, cb: (available: boolean) => void): () => void {
    let last = this.isAvailable(capabilityId)
    return this.subscribe(() => {
      const now = this.isAvailable(capabilityId)
      if (now !== last) {
        last = now
        cb(now)
      }
    })
  }

  async call<Res = any, Req = unknown>(
    capabilityId: string,
    input?: Req,
    opts?: {
      callerId?: string
      callerGrants?: string[]
      pluginEndpointBase?: string
      timeoutMs?: number
      signal?: AbortSignal
      _chain?: string[]
    },
  ): Promise<Res> {
    const callerId = opts?.callerId || 'shell'
    const chain = opts?._chain || []
    if (chain.length >= MAX_CALL_DEPTH || chain.includes(capabilityId)) {
      throw new Error(`ERR_CAPABILITY_CYCLE: ${[...chain, capabilityId].join(' -> ')}`)
    }

    // Wake any Manifest v2 lazy plugin providing `onCapability:<capabilityId>` before lookup!
    if (!this.localCaps.has(capabilityId) && !this.backendCaps.has(capabilityId) && this.wakeCapabilityHook) {
      await this.wakeCapabilityHook(capabilityId)
    }

    const backendOwner = this.backendCaps.get(capabilityId)
    const loc = this.localCaps.get(capabilityId)
    // Never allow a local handler to shadow a backend capability owned by a different module.
    if (loc && (!backendOwner || backendOwner.provider_id === loc.providerId)) {
      if (!this.isModuleEnabled(loc.providerId) || !this.isModuleEnabled(callerId)) {
        throw new Error(`ERR_CAPABILITY_UNAVAILABLE: ${capabilityId}`)
      }
      // Enforce Gate 3 (`cap:<capabilityId>`) when called by an external plugin or connector.
      if (opts?.pluginEndpointBase && callerId !== loc.providerId) {
        const grants = opts.callerGrants || []
        if (!grants.includes(`cap:${capabilityId}`) && !grants.includes('cap:*')) {
          throw new Error(`ERR_CAPABILITY_DENIED: 插件 ${callerId} 未获得调用能力 ${capabilityId} 的授权`)
        }
      }
      const ctl = new AbortController()
      const timeout = opts?.timeoutMs || 10_000
      const timer = window.setTimeout(() => ctl.abort(), timeout)
      if (opts?.signal) {
        opts.signal.addEventListener('abort', () => ctl.abort(), { once: true })
      }
      try {
        const res = await loc.handler(input ?? {}, { callerId, signal: ctl.signal })
        loc.callCount++
        loc.lastCalledAt = new Date().toISOString()
        loc.lastCaller = callerId
        if (callerId !== 'shell' && callerId !== loc.providerId) loc.consumers.add(callerId)
        this.emit()
        return res as Res
      } finally {
        window.clearTimeout(timer)
      }
    }

    // Sandboxed plugins & connectors route through their host-guarded endpoint so server-side 4-gate grants apply.
    const endpoint = opts?.pluginEndpointBase ? `${opts.pluginEndpointBase}/capabilities/call` : '/api/broker/v1/call'
    const body = opts?.pluginEndpointBase
      ? { capability: capabilityId, input: input ?? {}, timeout_ms: opts?.timeoutMs }
      : { capability: capabilityId, caller_id: callerId, input: input ?? {}, timeout_ms: opts?.timeoutMs }

    const res = await api<{ ok: boolean; result: Res }>(endpoint, {
      method: 'POST',
      body: JSON.stringify(body),
      signal: opts?.signal,
    })
    void this.refreshTopology()
    return res.result
  }

  // ---------------- Typed Extension Slots ----------------

  touchSlot(slotId: string) {
    this.wakeSlotHook?.(slotId)
  }

  contributeAction<TPayload = any>(entry: FrontendActionContribution<TPayload>): () => void {
    const cur = this.actionsBySlot.get(entry.target) || []
    const filtered = cur.filter((x) => !(x.contributorId === entry.contributorId && x.id === entry.id))
    this.actionsBySlot.set(entry.target, [...filtered, entry])
    this.emit()
    return () => {
      const list = this.actionsBySlot.get(entry.target) || []
      this.actionsBySlot.set(
        entry.target,
        list.filter((x) => !(x.contributorId === entry.contributorId && x.id === entry.id)),
      )
      this.emit()
    }
  }

  getActions<TPayload = any>(slotId: string, payload?: TPayload): FrontendActionContribution<TPayload>[] {
    const list = this.actionsBySlot.get(slotId) || []
    return list.filter((it) => {
      if (!this.isModuleEnabled(it.contributorId)) return false
      if (it.when) {
        try {
          return Boolean(it.when(payload as TPayload))
        } catch {
          return false
        }
      }
      return true
    })
  }

  contributeCard<TPayload = any>(entry: FrontendCardContribution<TPayload>): () => void {
    const cur = this.cardsBySlot.get(entry.target) || []
    const filtered = cur.filter((x) => !(x.contributorId === entry.contributorId && x.id === entry.id))
    this.cardsBySlot.set(entry.target, [...filtered, entry])
    this.emit()
    return () => {
      const list = this.cardsBySlot.get(entry.target) || []
      this.cardsBySlot.set(
        entry.target,
        list.filter((x) => !(x.contributorId === entry.contributorId && x.id === entry.id)),
      )
      this.emit()
    }
  }

  getCards<TPayload = any>(slotId: string, payload?: TPayload): FrontendCardContribution<TPayload>[] {
    const list = this.cardsBySlot.get(slotId) || []
    return list.filter((it) => {
      if (!this.isModuleEnabled(it.contributorId)) return false
      if (it.when) {
        try {
          return Boolean(it.when(payload as TPayload))
        } catch {
          return false
        }
      }
      return true
    })
  }

  getSnapshot = (): BrokerTopologySnapshot => {
    if (this.snapCache) return this.snapCache

    const capMap = new Map<string, CapabilityDescriptor>()
    for (const [id, c] of this.backendCaps) {
      capMap.set(id, c)
    }
    for (const [id, loc] of this.localCaps) {
      const existing = capMap.get(id)
      if (existing && existing.provider_id && existing.provider_id !== loc.providerId) {
        continue
      }
      const avail = this.isModuleEnabled(loc.providerId)
      capMap.set(id, {
        id,
        title: loc.title || existing?.title || id,
        description: loc.description || existing?.description,
        effect: loc.effect,
        visibility: existing?.visibility || 'public',
        provider_id: loc.providerId,
        available: avail,
        call_count: (existing?.call_count || 0) + loc.callCount,
        last_called_at: loc.lastCalledAt || existing?.last_called_at,
        last_caller: loc.lastCaller || existing?.last_caller,
        consumers: Array.from(new Set([...(existing?.consumers || []), ...loc.consumers])).sort(),
        source: existing ? 'backend' : 'frontend',
      })
    }
    const capabilities = [...capMap.values()].sort((a, b) => a.id.localeCompare(b.id))

    const slotMap = new Map<string, SlotDescriptor>()
    for (const [id, s] of this.backendSlots) {
      slotMap.set(id, { ...s, contributions: [...(s.contributions || [])] })
    }
    for (const [target, actions] of this.actionsBySlot) {
      const slot = slotMap.get(target) || {
        id: target,
        title: target,
        kind: 'action',
        owner_id: target.split('.')[0] || 'shell',
        owner_available: true,
        contributions: [],
      }
      const existingKeys = new Set(slot.contributions.map((c) => `${c.contributor_id}:${c.contribution.id}`))
      for (const act of actions) {
        if (!this.isModuleEnabled(act.contributorId)) continue
        const key = `${act.contributorId}:${act.id}`
        if (!existingKeys.has(key)) {
          existingKeys.add(key)
          slot.contributions.push({
            contributor_id: act.contributorId,
            contribution: { target, id: act.id, label: act.label, icon: act.icon, kind: 'action' },
          })
        }
      }
      slotMap.set(target, slot)
    }
    for (const [target, cards] of this.cardsBySlot) {
      const slot = slotMap.get(target) || {
        id: target,
        title: target,
        kind: 'card',
        owner_id: target.split('.')[0] || 'shell',
        owner_available: true,
        contributions: [],
      }
      const existingKeys = new Set(slot.contributions.map((c) => `${c.contributor_id}:${c.contribution.id}`))
      for (const card of cards) {
        if (!this.isModuleEnabled(card.contributorId)) continue
        const key = `${card.contributorId}:${card.id}`
        if (!existingKeys.has(key)) {
          existingKeys.add(key)
          slot.contributions.push({
            contributor_id: card.contributorId,
            contribution: { target, id: card.id, label: card.title, kind: 'card' },
          })
        }
      }
      slotMap.set(target, slot)
    }

    const slots = [...slotMap.values()].sort((a, b) => a.id.localeCompare(b.id))
    let totalCalls = 0
    let availCaps = 0
    for (const c of capabilities) {
      totalCalls += c.call_count || 0
      if (c.available) availCaps++
    }

    this.snapCache = {
      loaded: this.loaded,
      capabilities,
      slots,
      stats: {
        total_capabilities: capabilities.length,
        available_capabilities: availCaps,
        total_slots: slots.length,
        total_calls: totalCalls,
      },
    }
    return this.snapCache
  }
}

export const shellBroker = new ShellBroker()

export function useBrokerTopology(): BrokerTopologySnapshot {
  useEffect(() => {
    if (!shellBroker.getSnapshot().loaded) {
      void shellBroker.refreshTopology()
    }
  }, [])
  return useSyncExternalStore(shellBroker.subscribe, shellBroker.getSnapshot, shellBroker.getSnapshot)
}

export function useSlotActions<TPayload = any>(slotId: string, payload?: TPayload): FrontendActionContribution<TPayload>[] {
  useEffect(() => {
    shellBroker.touchSlot(slotId)
  }, [slotId])
  useSyncExternalStore(shellBroker.subscribe, shellBroker.getSnapshot, shellBroker.getSnapshot)
  return shellBroker.getActions(slotId, payload)
}

export function useSlotCards<TPayload = any>(slotId: string, payload?: TPayload): FrontendCardContribution<TPayload>[] {
  useEffect(() => {
    shellBroker.touchSlot(slotId)
  }, [slotId])
  useSyncExternalStore(shellBroker.subscribe, shellBroker.getSnapshot, shellBroker.getSnapshot)
  return shellBroker.getCards(slotId, payload)
}
