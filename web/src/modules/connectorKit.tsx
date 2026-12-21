import { useCallback, useEffect, useState } from 'react'
import { AlertTriangle, Loader2, Play, Plus, RotateCw, Settings2, Square } from 'lucide-react'
import { api } from '../api'
import { useShell } from '../shell/context'
import { readHash, writeHash } from '../shell/hash'
import { openLink } from '../shell/live'
import { ACTION_LABEL, localApi } from '@workbench-modules/localsvc/api'
import { StateBadge } from '@workbench-modules/localsvc/shared'
import { Card } from '../ui/kit'
import type { LocalAction, LocalOverview, LocalSnapshot } from '@workbench-modules/localsvc/types'
import type { ConnectorServiceRef } from '../components/ConnectorsModal'
import { startPolling } from '../hooks/usePolling'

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
    <div className="mb-6 flex items-start justify-between gap-3 rounded-lg border border-hairline border-l-[3px] border-l-tone-warn bg-canvas shadow-xs p-4 text-[13px] text-body">
      <div className="flex items-start gap-2.5">
        <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-tone-warn" />
        <div>
          <div className="font-medium text-ink">{c.state === 'error' ? `${c.title} 未连接` : `正在检测 ${c.title} 连接…`}</div>
          {c.message && <div className="mt-1 break-all font-mono text-[12px] text-muted">{c.message}</div>}
        </div>
      </div>
      <button type="button" onClick={() => openConnectors(id)} className="ui-btn shrink-0">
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
  const { notify } = useShell()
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
    return startPolling(load, 10000)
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
    <Card flush title="运行服务" description="proxyd 进程对应的系统服务">
      <ul className="divide-y divide-hairline-soft">
        {services.map((ref) => {
          const svc = find(ref)
          return (
            <li key={ref.kind + ref.ref} className="flex items-center justify-between gap-3 px-5 py-3.5">
              <div className="min-w-0">
                <div className="truncate text-[13px] font-medium text-ink">{ref.name}</div>
                <div className="truncate font-mono text-[11px] text-muted">
                  {ref.kind} · {ref.ref}
                </div>
              </div>
              {all === null ? (
                <Loader2 className="h-3.5 w-3.5 animate-spin text-muted" />
              ) : svc ? (
                <div className="flex shrink-0 items-center gap-1">
                  <StateBadge state={svc.status.state} />
                  {svc.status.state === 'running' ? (
                    <>
                      <IconBtn title="重启" busy={busy === svc.id + 'restart'} onClick={() => control(svc, 'restart')} icon={RotateCw} />
                      <IconBtn title="停止" busy={busy === svc.id + 'stop'} onClick={() => control(svc, 'stop')} icon={Square} />
                    </>
                  ) : (
                    <IconBtn title="启动" busy={busy === svc.id + 'start'} onClick={() => control(svc, 'start')} icon={Play} />
                  )}
                  <button type="button" onClick={() => openLink({ module: 'local', tab: 'services', ref: svc.id })} className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]">
                    详情
                  </button>
                </div>
              ) : (
                <button type="button" disabled={busy === 'add' + ref.ref} onClick={() => adopt(ref)} className="ui-btn h-8 shrink-0">
                  {busy === 'add' + ref.ref ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
                  纳管到本机服务
                </button>
              )}
            </li>
          )
        })}
      </ul>
    </Card>
  )
}

function IconBtn({ title, busy, onClick, icon: Icon }: { title: string; busy: boolean; onClick: () => void; icon: any }) {
  return (
    <button type="button" title={title} aria-label={title} disabled={busy} onClick={onClick} className="ui-icon-btn h-7 w-7 disabled:opacity-50">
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
