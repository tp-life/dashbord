import { useCallback, useEffect, useState } from 'react'
import { AlertTriangle, Loader2, Play, Plus, RotateCw, Server, Settings2, Square } from 'lucide-react'
import { api } from '../api'
import { useShell } from '../shell/context'
import { readHash, writeHash } from '../shell/hash'
import { ACTION_LABEL, localApi } from './local/api'
import { StateBadge } from './local/shared'
import type { LocalAction, LocalOverview, LocalSnapshot } from './local/types'
import type { ConnectorServiceRef } from '../components/ConnectorsModal'

/** Tab state persisted in the URL hash, following hash edits while the module is active. */
export function useModuleTab<T extends string>(module: string, valid: readonly T[], fallback: T, active: boolean) {
  const [tab, setTabState] = useState<T>(() => {
    const h = readHash()
    return h.module === module && valid.includes(h.tab as T) ? (h.tab as T) : fallback
  })
  const setTab = useCallback(
    (t: T) => {
      setTabState(t)
      writeHash(module, t)
    },
    [module],
  )
  useEffect(() => {
    if (active) writeHash(module, tab)
  }, [active, module, tab])
  return [tab, setTab] as const
}

/** Banner shown when the integration is enabled but unreachable. */
export function ConnectorStateBanner({ id }: { id: string }) {
  const { connectors, openConnectors } = useShell()
  const c = connectors.find((x) => x.id === id)
  if (!c || c.state === 'ok') return null
  return (
    <div className="mb-4 flex items-start justify-between gap-3 rounded-xl border border-amber-500/30 bg-amber-500/5 p-3.5 text-xs text-amber-200">
      <div className="flex items-start gap-2">
        <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
        <div>
          <div className="font-medium">{c.state === 'error' ? `${c.title} 未连接` : `正在检测 ${c.title} 连接…`}</div>
          {c.message && <div className="mt-0.5 opacity-80">{c.message}</div>}
        </div>
      </div>
      <button type="button" onClick={() => openConnectors(id)} className="inline-flex shrink-0 items-center gap-1 rounded-lg border border-amber-500/30 px-2.5 py-1 hover:bg-amber-500/10">
        <Settings2 className="h-3.5 w-3.5" /> 去配置
      </button>
    </div>
  )
}

/**
 * Links an integration to the local service that runs it (via the local services module):
 * shows its state with start/stop/restart, or offers to add it to the local services list.
 */
export function ServiceLinkCard({ services }: { services: ConnectorServiceRef[] }) {
  const { notify, setModule } = useShell()
  const [all, setAll] = useState<LocalSnapshot[] | null>(null)
  const [busy, setBusy] = useState<string>('')

  const load = useCallback(async () => {
    try {
      const ov = await api<LocalOverview>('/api/local/overview')
      setAll(ov.services)
    } catch {
      setAll([])
    }
  }, [])
  useEffect(() => {
    load()
    const t = setInterval(load, 10000)
    return () => clearInterval(t)
  }, [load])

  if (!services.length) return null

  const find = (ref: ConnectorServiceRef) =>
    all?.find((s) => s.kind === ref.kind && s.ref === ref.ref && (s.scope || 'system') === (ref.scope || 'system'))

  const control = async (svc: LocalSnapshot, action: LocalAction) => {
    setBusy(svc.id + action)
    try {
      await localApi.control(svc.id, action)
      notify(`${svc.name}：已${ACTION_LABEL[action]}`)
      load()
    } catch (e: any) {
      notify(`${svc.name} ${ACTION_LABEL[action]}失败：${e.message}`, true)
    } finally {
      setBusy('')
    }
  }

  const adopt = async (ref: ConnectorServiceRef) => {
    setBusy('add' + ref.ref)
    try {
      await localApi.create({ kind: ref.kind as any, ref: ref.ref, scope: (ref.scope || 'system') as any, name: ref.name })
      notify(`已将 ${ref.name} 加入本机服务`)
      load()
    } catch (e: any) {
      notify(`纳管失败：${e.message}`, true)
    } finally {
      setBusy('')
    }
  }

  return (
    <div className="ui-card space-y-2 p-4 text-xs">
      <div className="flex items-center gap-1.5 font-semibold text-slate-200">
        <Server className="h-3.5 w-3.5 text-teal-400" /> 运行服务
      </div>
      {services.map((ref) => {
        const svc = find(ref)
        return (
          <div key={ref.kind + ref.ref} className="flex items-center justify-between gap-2 rounded-lg border border-slate-800 bg-slate-950/50 px-3 py-2">
            <div className="min-w-0">
              <div className="truncate font-medium text-slate-200">{ref.name}</div>
              <div className="truncate font-mono text-[11px] text-slate-500">
                {ref.kind} · {ref.ref}
              </div>
            </div>
            {all === null ? (
              <Loader2 className="h-3.5 w-3.5 animate-spin text-slate-500" />
            ) : svc ? (
              <div className="flex shrink-0 items-center gap-1.5">
                <StateBadge state={svc.status.state} />
                {svc.status.state === 'running' ? (
                  <>
                    <IconBtn title="重启" busy={busy === svc.id + 'restart'} onClick={() => control(svc, 'restart')} icon={RotateCw} />
                    <IconBtn title="停止" busy={busy === svc.id + 'stop'} onClick={() => control(svc, 'stop')} icon={Square} />
                  </>
                ) : (
                  <IconBtn title="启动" busy={busy === svc.id + 'start'} onClick={() => control(svc, 'start')} icon={Play} />
                )}
                <button type="button" onClick={() => setModule('local')} className="rounded px-1.5 py-1 text-[11px] text-slate-400 hover:bg-slate-800 hover:text-slate-200">
                  详情
                </button>
              </div>
            ) : (
              <button
                type="button"
                disabled={busy === 'add' + ref.ref}
                onClick={() => adopt(ref)}
                className="inline-flex shrink-0 items-center gap-1 rounded-lg border border-slate-700 px-2 py-1 text-[12px] text-slate-300 hover:bg-slate-800 disabled:opacity-50"
              >
                {busy === 'add' + ref.ref ? <Loader2 className="h-3 w-3 animate-spin" /> : <Plus className="h-3 w-3" />}
                纳管到本机服务
              </button>
            )}
          </div>
        )
      })}
    </div>
  )
}

function IconBtn({ title, busy, onClick, icon: Icon }: { title: string; busy: boolean; onClick: () => void; icon: any }) {
  return (
    <button type="button" title={title} disabled={busy} onClick={onClick} className="rounded p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-100 disabled:opacity-50">
      {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Icon className="h-3.5 w-3.5" />}
    </button>
  )
}

/** Loads the integration's spec (services etc.) from the connectors API. */
export function useConnectorSpec(id: string) {
  const [services, setServices] = useState<ConnectorServiceRef[]>([])
  useEffect(() => {
    api<{ connectors: { spec: { id: string; services?: ConnectorServiceRef[] } }[] }>('/api/connectors')
      .then((r) => setServices(r.connectors.find((c) => c.spec.id === id)?.spec.services || []))
      .catch(() => {})
  }, [id])
  return { services }
}
