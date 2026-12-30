/** 组网首页的 FRP 插槽。列表、开关及快速暴露均在本模块内处理，不向宿主交付配置。 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { Cable, ExternalLink, Loader2, Play, Plus, Square } from 'lucide-react'
import { api, openLink, Tag, useLiveEvent, useShell } from './runtime'
import { CopyText } from './ConnectGuide'
import { type FrpProxy, type Overview, isP2P } from './FrpPages'
import { QuickExposeModal } from './QuickExposeModal'
import { localTarget, opensInBrowser, publicAddr } from './tunnelUtil'
import { switchProxy } from './proxySwitch'

/** 无参数，返回隧道快捷列表。读取失败撤下操作，避免把连接故障显示为还没有隧道。 */
export function FrpNetworkHomeV1() {
  const { notify } = useShell()
  const [frp, setFrp] = useState<Overview | null>(null)
  const [failed, setFailed] = useState(false)
  const [busyId, setBusyId] = useState('')
  const [exposing, setExposing] = useState(false)
  const reading = useRef<AbortController | null>(null)
  const mounted = useRef(false)
  const writing = useRef(false)

  /** 无参数，返回 Promise<void>。事件和写后读取只允许最后一次请求更新页面，取消无需提示。 */
  const load = useCallback(async () => {
    if (!mounted.current) return
    reading.current?.abort()
    const request = new AbortController()
    reading.current = request
    try {
      const next = await api<Overview>('/api/frp/overview', { signal: request.signal })
      if (request.signal.aborted) return
      setFrp(next)
      setFailed(false)
      if (!next.servers.length || next.local_unsupported) setExposing(false)
    } catch {
      if (request.signal.aborted) return
      setFrp(null)
      setFailed(true)
      setExposing(false)
    }
  }, [])

  useEffect(() => {
    mounted.current = true
    void load()
    return () => {
      mounted.current = false
      reading.current?.abort()
    }
  }, [load])
  useLiveEvent(useCallback((msg) => {
    if (msg.type === 'frp.changed' || msg.type === 'reset') void load()
  }, [load]))

  /** 接收 p（FrpProxy，用户选中的版本），返回 Promise<void>。同一时间只发一笔写入，网络异常后只读核对。 */
  const toggleProxy = async (p: FrpProxy) => {
    if (writing.current || !mounted.current) return
    writing.current = true
    setBusyId(p.id)
    try {
      const r = await switchProxy(p)
      if (mounted.current) notify(r.warning || (p.enabled ? '已停用隧道' : '已启用隧道'), Boolean(r.warning))
    } catch (error) {
      if (mounted.current) notify(error instanceof Error ? error.message : '隧道状态待确认', true)
    } finally {
      await load()
      writing.current = false
      if (mounted.current) setBusyId('')
    }
  }

  if (!frp) return failed
    ? <button className="ui-btn m-3" type="button" onClick={() => void load()}>无法读取 FRP 隧道，重试</button>
    : <div className="px-4 py-3 text-xs text-muted">正在读取 FRP 隧道…</div>
  const srvById = new Map((frp?.servers || []).map((s) => [s.id, s]))
  const cliById = new Map((frp?.clients || []).map((c) => [c.id, c]))
  const proxies = [...(frp?.proxies || [])].sort((a, b) => Number(b.enabled) - Number(a.enabled)).slice(0, 6)
  const enabledCount = frp?.proxies.filter((p) => p.enabled).length ?? 0

  return (
    <>
      <div className="flex items-center justify-between gap-2 px-4 pt-2 text-[11px] text-muted">
        <button type="button" className="hover:text-ink" onClick={() => openLink({ module: 'network', tab: 'frp-tunnels' })}>
          FRP · {frp.servers.length} 服务端 · {enabledCount} 条启用隧道
        </button>
        {frp.servers.length > 0 && !frp.local_unsupported && (
          <button type="button" onClick={() => setExposing(true)} className="inline-flex items-center gap-1 rounded p-1 hover:bg-surface-strong hover:text-ink">
            <Plus className="h-3.5 w-3.5" /> 暴露本地 Web
          </button>
        )}
      </div>
      <div className="min-h-0 flex-1 divide-y divide-hairline-soft overflow-y-auto px-4">
        {proxies.length === 0 ? (
          <div className="flex flex-col items-center justify-center gap-2 py-7 text-center text-[12px] text-muted">
            <Cable className="h-4 w-4 opacity-60" />
            <span>还没有 FRP 隧道</span>
            <button type="button" onClick={() => openLink({ module: 'network', tab: 'frp-tunnels' })} className="ui-btn h-7 px-2.5 text-[11.5px]">
              去创建隧道
            </button>
          </div>
        ) : (
          proxies.map((p) => {
            const c = cliById.get(p.client_id)
            const srv = c ? srvById.get(c.server_id) : undefined
            const addr = publicAddr(p, srv)
            const isBusy = busyId === p.id
            return (
              <div key={p.id} className={`flex items-center justify-between gap-2 py-2 text-[12px] ${p.enabled ? '' : 'opacity-55'}`}>
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <span className="truncate font-medium text-ink">{p.name}</span>
                    <Tag mono>{p.type.toUpperCase()}</Tag>
                  </div>
                  <div className="truncate font-mono text-[11px] text-muted">
                    {isP2P(p.type) || p.type === 'visitor' ? localTarget(p) : addr || localTarget(p)}
                  </div>
                </div>
                <div className="flex shrink-0 items-center gap-0.5">
                  {addr && (
                    <>
                      <CopyText text={addr} />
                      {opensInBrowser(p) && (
                        <a href={addr} target="_blank" rel="noreferrer" className="rounded p-1 text-muted hover:bg-surface-strong hover:text-ink" title="浏览器打开">
                          <ExternalLink className="h-3.5 w-3.5" />
                        </a>
                      )}
                    </>
                  )}
                  <button
                    type="button"
                    disabled={Boolean(busyId) || !p.revision}
                    onClick={() => toggleProxy(p)}
                    className="rounded p-1 text-muted hover:bg-surface-strong hover:text-ink"
                    title={p.enabled ? '停用隧道' : '启用隧道'}
                  >
                    {isBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : p.enabled ? <Square className="h-3.5 w-3.5" /> : <Play className="h-3.5 w-3.5" />}
                  </button>
                </div>
              </div>
            )
          })
        )}
      </div>
      {exposing && <QuickExposeModal open onClose={() => setExposing(false)} onExposed={() => void load()} />}
    </>
  )
}
