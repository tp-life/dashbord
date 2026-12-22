import { useEffect, useMemo, useRef, type ReactNode } from 'react'
import { CalendarDays } from 'lucide-react'
import type { CommandSpec, WorkbenchLiveEvent, WorkbenchModuleContext } from '@workbench/sdk'
import {
  bindScheduleContext,
  ScheduleEnvProvider,
  setSchedulePushAdapter,
} from '@workbench-modules/schedule/runtime'
import { api } from '../api'
import { disablePush, enablePush, pushStatus, pushSupport, testPush } from './push'
import { shellBroker, type FrontendActionContribution } from './broker'
import { useShell, type PanelSettingsTab } from './context'
import { hostConfirm, hostOpenReactDrawer } from './hostUI'
import { openLink, useLiveEvent } from './live'

/**
 * Bridges Dashbord's native shell (`useShell`, `useLive`, `shellBroker`, Web Push, and hash routing)
 * into a standard `@workbench/sdk` `WorkbenchModuleContext` and wraps the app in `<ScheduleEnvProvider>`
 * so `@workbench-modules/schedule` runs with 100% native flagship UX.
 */
export function WorkbenchScheduleHost({ children }: { children: ReactNode }) {
  const shell = useShell()
  const liveSubsRef = useRef<Set<(ev: WorkbenchLiveEvent) => void>>(new Set())
  const dynamicCmdsRef = useRef<Map<symbol, CommandSpec[]>>(new Map())

  // Inject Dashbord's native Web Push implementation so Schedule SettingsPane keeps full push support.
  useEffect(() => {
    setSchedulePushAdapter({
      pushSupport,
      pushStatus,
      enablePush,
      disablePush,
      testPush,
    })
    return () => setSchedulePushAdapter(null)
  }, [])

  // Forward Dashbord's SSE stream to `ctx.events` subscribers (the module's own hooks read the shell's live layer).
  useLiveEvent((msg) => {
    const ev: WorkbenchLiveEvent = {
      type: msg.type,
      source: msg.activity?.link?.module,
      summary: msg.activity?.title,
      detail: msg.activity?.detail,
      severity: msg.activity?.severity,
      link: msg.activity?.link,
      seq: msg.activity?.seq,
      payload: msg,
    }
    liveSubsRef.current.forEach((cb) => {
      try {
        cb(ev)
      } catch {
        // isolate subscriber errors
      }
    })
  })

  const ctx = useMemo<WorkbenchModuleContext>(() => {
    const flushCommands = () => {
      const all: CommandSpec[] = []
      dynamicCmdsRef.current.forEach((items) => all.push(...items))
      // ctx.commands of the schedule ctx (the module's own palette commands use the 'schedule' group).
      shell.registerCommands(
        'schedule:ctx',
        all.map((c) => ({
          id: c.id,
          category: '日程',
          title: c.title,
          sub: c.sub,
          icon: CalendarDays,
          module: 'schedule',
          run: () => c.run(ctx),
        })),
      )
    }

    const ctx: WorkbenchModuleContext = {
      moduleId: 'schedule',
      brand: {
        app_id: 'dashbord',
        app_name: shell.authStatus?.app_name || 'Dashbord',
        version: 'flagship',
        session_cookie: 'dashbord_session',
        storage_prefix: 'dashbord:',
        sync_prefix: 'dashbord-sync',
        default_theme: 'system',
        profile: 'desktop',
        allow_exec: true,
        require_auth: Boolean(shell.authStatus?.auth_required),
      },
      theme: shell.resolvedTheme === 'dark' ? 'dark' : 'light',
      ui: {
        confirm: (opts) => hostConfirm(opts),
        openDrawer: (opts) => hostOpenReactDrawer(opts),
        toast: (opts) => {
          shell.notify(opts.message, {
            isError: opts.tone === 'error',
            duration: opts.durationMs,
            link: opts.link,
            actionLabel: opts.actionLabel,
            onClick: opts.onAction,
            buttons: opts.buttons,
          })
        },
      },
      media: {
        mainTrack: null,
        mainStatus: 'idle',
        ambientTrack: null,
        ambientPlaying: false,
        ambientVolume: 0.5,
        autoDuck: true,
        ducked: false,
        volume: 1,
        playMain: () => {},
        toggleMain: () => {},
        pauseMain: () => {},
        closeMain: () => {},
        playAmbient: () => {},
        stopAmbient: () => {},
        setAmbientVolume: () => {},
        setAutoDuck: () => {},
        playSfx: () => {},
        setVolume: () => {},
      },
      events: {
        subscribe: (cb) => {
          liveSubsRef.current.add(cb)
          return () => {
            liveSubsRef.current.delete(cb)
          }
        },
      },
      capabilities: {
        provide: (capabilityId, handler) =>
          shellBroker.provide(
            'schedule',
            { id: capabilityId, effect: 'write' },
            (input, meta) => handler(input, { callerId: meta.callerId }),
          ),
        isAvailable: (capabilityId) => shellBroker.isAvailable(capabilityId),
        onAvailabilityChange: (capabilityId, cb) => shellBroker.onAvailabilityChange(capabilityId, cb),
        call: (capabilityId, input, opts) =>
          shellBroker.call(capabilityId, input, { callerId: 'schedule', timeoutMs: opts?.timeoutMs }),
        getTopology: () => shellBroker.getSnapshot(),
        refreshTopology: async () => {
          await shellBroker.refreshTopology()
          return shellBroker.getSnapshot()
        },
      },
      slots: {
        contributeAction: (contrib) =>
          shellBroker.contributeAction<FrontendActionContribution>({
            id: contrib.id,
            contributorId: contrib.contributorId,
            target: contrib.target,
            label: contrib.label,
            icon: contrib.icon,
            when: contrib.when,
            run: (payload) => contrib.run(payload, ctx),
          }),
        getActions: (targetSlot, payload) =>
          shellBroker.getActions<FrontendActionContribution>(targetSlot, payload).map((a) => ({
            id: a.id,
            contributorId: a.contributorId,
            target: a.target,
            label: a.label,
            icon: a.icon,
            when: a.when,
            run: (p) => a.run(p),
          })),
        contributeCard: () => () => {},
        getCards: () => [],
        subscribe: (cb) => shellBroker.subscribe(cb),
      },
      commands: {
        register: (items) => {
          const tok = Symbol('schedule-cmd')
          dynamicCmdsRef.current.set(tok, items)
          flushCommands()
          return () => {
            if (dynamicCmdsRef.current.delete(tok)) {
              flushCommands()
            }
          }
        },
      },
      blobs: {
        put: async (data, mimeType) => {
          const bodyPayload: BodyInit =
            data instanceof Uint8Array
              ? new Blob([data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength) as ArrayBuffer], {
                  type: mimeType || 'application/octet-stream',
                })
              : data instanceof ArrayBuffer
                ? new Blob([data], { type: mimeType || 'application/octet-stream' })
                : data
          const resp = await fetch('/api/blobs/v1/schedule', {
            method: 'POST',
            headers: { 'Content-Type': mimeType || 'application/octet-stream' },
            body: bodyPayload,
          })
          const out = await resp.json().catch(() => ({}))
          if (!resp.ok) throw new Error(out.error || `HTTP ${resp.status}`)
          const blob = out.blob || {}
          return {
            sha256: blob.sha256,
            module_id: blob.module_id,
            size: blob.size,
            mime: blob.mime,
            synced: Boolean(blob.synced),
            url: `/api/blobs/v1/schedule/${encodeURIComponent(blob.sha256)}`,
          }
        },
        url: (sha256) => `/api/blobs/v1/schedule/${encodeURIComponent(sha256)}`,
      },
      navigate: (target) => openLink(target),
      collection: (name) => {
        const base = `/api/collections/v1/schedule/${encodeURIComponent(name)}`
        const recordURL = (id: string) => `${base}/${encodeURIComponent(id)}`
        return {
          async list(filter) {
            const qs = new URLSearchParams()
            if (filter?.idxStr1) qs.set('idx_str_1', filter.idxStr1)
            if (filter?.idxStr2) qs.set('idx_str_2', filter.idxStr2)
            if (filter?.num1Min !== undefined) qs.set('num_1_min', String(filter.num1Min))
            if (filter?.num1Max !== undefined) qs.set('num_1_max', String(filter.num1Max))
            if (filter?.q) qs.set('q', filter.q)
            if (filter?.orderBy) qs.set('order_by', filter.orderBy)
            if (filter?.limit !== undefined) qs.set('limit', String(filter.limit))
            if (filter?.offset !== undefined) qs.set('offset', String(filter.offset))
            const q = qs.toString()
            const res = await api<{ items: any[]; total: number }>(`${base}${q ? `?${q}` : ''}`)
            return { items: res.items || [], total: res.total || 0 }
          },
          async get(recordId) {
            const res = await api<{ exists: boolean; record: any }>(recordURL(recordId))
            return res.exists ? res.record : null
          },
          async put(recordId, data, opts) {
            const res = await api<{ record: any }>(recordURL(recordId), {
              method: 'PUT',
              body: JSON.stringify({
                data,
                secrets: opts?.secrets,
                idx_str_1: opts?.idxStr1 || '',
                idx_str_2: opts?.idxStr2 || '',
                idx_num_1: opts?.idxNum1 || 0,
                search_text: opts?.searchText || '',
                local_only: Boolean(opts?.localOnly),
              }),
            })
            return res.record
          },
          async patch(recordId, partial, opts) {
            const res = await api<{ record: any }>(recordURL(recordId), {
              method: 'PATCH',
              body: JSON.stringify({
                patch: partial,
                secrets: opts?.secrets,
                clear_secrets: opts?.clearSecrets,
                idx_str_1: opts?.idxStr1,
                idx_str_2: opts?.idxStr2,
                idx_num_1: opts?.idxNum1,
                search_text: opts?.searchText,
              }),
            })
            return res.record
          },
          async remove(recordId) {
            const res = await api<{ deleted: boolean }>(recordURL(recordId), { method: 'DELETE' })
            return Boolean(res.deleted)
          },
        }
      },
      apiFetch: <T = any,>(path: string, init?: RequestInit) => api<T>(path, init),
    }
    return ctx
  }, [shell])

  bindScheduleContext(ctx)

  return (
    <ScheduleEnvProvider ctx={ctx}>
      {children}
    </ScheduleEnvProvider>
  )
}
