import { useEffect, useMemo, useState } from 'react'
import { Cable, CheckCircle2, ExternalLink, Loader2 } from 'lucide-react'
import { api } from '../../../api'
import { useShell } from '../../../shell/context'
import { openLink } from '../../../shell/live'
import { Notice, Segmented } from '../../../ui/kit'
import { CopyText } from './ConnectGuide'
import { type FrpProxy, type Overview, Modal, serverLabel } from './FrpPages'
import { publicAddr } from './FrpTunnels'

const WEB_PORTS = new Set([80, 3000, 3001, 4173, 5000, 5173, 8000, 8080, 8888, 9000])

export interface QuickExposeProps {
  open: boolean
  defaultName: string
  localPort: number
  localIP?: string
  hostId?: string // empty = local machine
  onClose: () => void
  onExposed?: (addr: string, proxy: FrpProxy) => void
}

function sanitizeSlug(s: string, port: number): string {
  const clean = s
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 24)
  return clean || `svc-${port}`
}

function pickFreePort(ov: Overview, serverId: string, type: 'tcp' | 'udp'): number {
  const srv = ov.servers.find((s) => s.id === serverId)
  const ranges: [number, number][] = []
  if (srv?.allow_ports) {
    for (const seg of srv.allow_ports.split(',')) {
      const part = seg.trim()
      if (!part) continue
      const [a, b] = part.split('-').map((x) => Number(x.trim()))
      if (Number.isFinite(a) && a > 0) ranges.push([a, Number.isFinite(b) && b >= a ? b : a])
    }
  }
  if (ranges.length === 0) ranges.push([6000, 65535])
  const cliIds = new Set(ov.clients.filter((c) => c.server_id === serverId).map((c) => c.id))
  const used = new Set(ov.proxies.filter((p) => cliIds.has(p.client_id) && p.type === type).map((p) => p.remote_port))
  for (const [lo, hi] of ranges) {
    for (let port = lo; port <= hi; port++) {
      if (!used.has(port) && port !== srv?.bind_port && port !== srv?.dashboard_port) return port
    }
  }
  return ranges[0][0]
}

/** Lightweight in-place modal to expose a local/project/service port via FRP without leaving the page. */
export function QuickExposeModal({ open, defaultName, localPort, localIP = '127.0.0.1', hostId = '', onClose, onExposed }: QuickExposeProps) {
  const { notify } = useShell()
  const [ov, setOv] = useState<Overview | null>(null)
  const [loading, setLoading] = useState(false)
  const [serverId, setServerId] = useState('')
  const [type, setType] = useState<'http' | 'tcp'>('tcp')
  const [name, setName] = useState('')
  const [subdomain, setSubdomain] = useState('')
  const [remotePort, setRemotePort] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [result, setResult] = useState<{ addr: string; proxy: FrpProxy; warning?: string } | null>(null)

  useEffect(() => {
    if (!open) return
    setResult(null)
    setErr('')
    setLoading(true)
    const slug = sanitizeSlug(defaultName, localPort)
    setName(slug)
    setSubdomain(slug)
    api<Overview>('/api/frp/overview')
      .then((data) => {
        setOv(data)
        const existingClient = data.clients.find((c) => (hostId ? c.host_id === hostId : c.local))
        const pickedSrvId = existingClient?.server_id || data.servers[0]?.id || ''
        setServerId(pickedSrvId)
        const srv = data.servers.find((s) => s.id === pickedSrvId)
        const preferHTTP = Boolean(srv?.subdomain_host && WEB_PORTS.has(localPort))
        setType(preferHTTP ? 'http' : 'tcp')
        setRemotePort(String(pickFreePort(data, pickedSrvId, 'tcp')))
      })
      .catch((e: any) => setErr(e.message))
      .finally(() => setLoading(false))
  }, [open, defaultName, localPort, hostId])

  const selectedServer = useMemo(() => ov?.servers.find((s) => s.id === serverId), [ov, serverId])
  const matchedClient = useMemo(
    () => ov?.clients.find((c) => (hostId ? c.host_id === hostId : c.local) && c.server_id === serverId) || ov?.clients.find((c) => (hostId ? c.host_id === hostId : c.local)),
    [ov, hostId, serverId],
  )

  if (!open) return null

  const submit = async () => {
    if (!ov || !selectedServer) return
    setBusy(true)
    setErr('')
    try {
      let clientId = matchedClient?.id || ''
      if (!clientId) {
        if (hostId) {
          throw new Error('该远程机器尚未安装 frpc，请先在「组网 · 客户端」中安装 frpc')
        }
        if (ov.local_unsupported) {
          throw new Error(ov.local_unsupported)
        }
        const installed = await api<{ client: { id: string } }>('/api/frp/clients/local', {
          method: 'POST',
          body: JSON.stringify({ server_id: selectedServer.id }),
        })
        clientId = installed.client.id
      }

      const body: Record<string, any> = {
        client_id: clientId,
        name: name.trim() || sanitizeSlug(defaultName, localPort),
        type,
        local_ip: localIP,
        local_port: localPort,
        enabled: true,
      }
      if (type === 'http') {
        body.subdomain = subdomain.trim() || sanitizeSlug(defaultName, localPort)
      } else {
        body.remote_port = Number(remotePort) || pickFreePort(ov, selectedServer.id, 'tcp')
      }

      const res = await api<{ proxy: FrpProxy; warning?: string }>('/api/frp/proxies', {
        method: 'POST',
        body: JSON.stringify(body),
      })
      const addr = publicAddr(res.proxy, selectedServer)
      setResult({ addr, proxy: res.proxy, warning: res.warning })
      notify(res.warning || `端口 :${localPort} 已暴露至 ${addr}`, Boolean(res.warning))
      onExposed?.(addr, res.proxy)
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Modal title={`暴露端口 ${localIP}:${localPort}`} onClose={onClose}>
      {loading ? (
        <div className="flex items-center justify-center py-8">
          <Loader2 className="h-5 w-5 animate-spin text-muted" />
        </div>
      ) : result ? (
        <div className="space-y-3">
          <div className="rounded-lg border border-tone-ok/30 bg-tone-ok-soft/40 p-3.5">
            <div className="flex items-center gap-1.5 text-[13px] font-medium text-tone-ok">
              <CheckCircle2 className="h-4 w-4" /> 隧道已生效并热加载
            </div>
            <div className="mt-2 flex items-center justify-between gap-2 rounded bg-canvas/80 px-2.5 py-2 font-mono text-[12.5px]">
              <span className="truncate">{result.addr}</span>
              <div className="flex shrink-0 items-center gap-1">
                <CopyText text={result.addr} label="复制" />
                {result.proxy.type === 'http' && (
                  <a href={result.addr} target="_blank" rel="noreferrer" className="rounded p-1 text-tone-info hover:bg-surface-strong" title="打开">
                    <ExternalLink className="h-3.5 w-3.5" />
                  </a>
                )}
              </div>
            </div>
            {result.warning && <div className="mt-2 text-[11.5px] text-tone-warn">{result.warning}</div>}
          </div>
          <div className="flex justify-between pt-1">
            <button
              type="button"
              onClick={() => {
                onClose()
                openLink({ module: 'network', tab: 'frp-tunnels' })
              }}
              className="ui-btn"
            >
              <Cable className="h-3.5 w-3.5" /> 去组网 · 隧道管理
            </button>
            <button type="button" onClick={onClose} className="ui-btn ui-btn-primary">
              完成
            </button>
          </div>
        </div>
      ) : !ov || ov.servers.length === 0 ? (
        <div className="space-y-3">
          <Notice tone="info">还没有配置 FRP 服务端（frps），请先到「组网 · 服务端」安装或添加一台 frps。</Notice>
          <div className="flex justify-end gap-2">
            <button type="button" onClick={onClose} className="ui-btn">
              取消
            </button>
            <button
              type="button"
              onClick={() => {
                onClose()
                openLink({ module: 'network', tab: 'frp-servers' })
              }}
              className="ui-btn ui-btn-primary"
            >
              去添加服务端
            </button>
          </div>
        </div>
      ) : (
        <div className="space-y-3">
          {err && <Notice tone="error">{err}</Notice>}
          <div>
            <label className="mb-1 block text-[12px] font-medium text-ink">目标服务端（frps）</label>
            <select
              value={serverId}
              onChange={(e) => {
                const nextId = e.target.value
                setServerId(nextId)
                const srv = ov.servers.find((s) => s.id === nextId)
                if (type === 'http' && !srv?.subdomain_host) setType('tcp')
                setRemotePort(String(pickFreePort(ov, nextId, 'tcp')))
              }}
              className="ui-select"
            >
              {ov.servers.map((s) => (
                <option key={s.id} value={s.id}>
                  {serverLabel(s)} ({s.addr}:{s.bind_port}){s.subdomain_host ? ` · *.${s.subdomain_host}` : ''}
                </option>
              ))}
            </select>
          </div>

          <div className="flex items-center justify-between">
            <span className="text-[12px] font-medium text-ink">暴露方式</span>
            <Segmented
              value={type}
              onChange={setType}
              options={[
                ...(selectedServer?.subdomain_host ? [{ value: 'http' as const, label: 'HTTPS 子域名' }] : []),
                { value: 'tcp' as const, label: 'TCP 公网端口' },
              ]}
            />
          </div>

          <div className="grid grid-cols-2 gap-2.5">
            <div>
              <label className="mb-1 block text-[12px] font-medium text-ink">隧道名称</label>
              <input value={name} onChange={(e) => setName(e.target.value)} className="ui-input font-mono" />
            </div>
            {type === 'http' ? (
              <div>
                <label className="mb-1 block text-[12px] font-medium text-ink">子域名</label>
                <div className="flex items-center gap-1">
                  <input value={subdomain} onChange={(e) => setSubdomain(e.target.value)} className="ui-input font-mono" />
                </div>
                {selectedServer?.subdomain_host && (
                  <div className="mt-1 truncate font-mono text-[11px] text-muted">
                    https://{subdomain || '…'}.{selectedServer.subdomain_host}
                  </div>
                )}
              </div>
            ) : (
              <div>
                <label className="mb-1 block text-[12px] font-medium text-ink">远端公网端口</label>
                <input value={remotePort} onChange={(e) => setRemotePort(e.target.value)} className="ui-input font-mono" />
                {selectedServer && (
                  <div className="mt-1 font-mono text-[11px] text-muted">
                    {selectedServer.addr}:{remotePort || '…'}
                  </div>
                )}
              </div>
            )}
          </div>

          {!matchedClient && !hostId && (
            <Notice tone="info">本机尚未安装 frpc，点击确认将自动安装本机 frpc 并立即启用该隧道。</Notice>
          )}

          <div className="flex justify-end gap-2 pt-1">
            <button type="button" onClick={onClose} className="ui-btn">
              取消
            </button>
            <button type="button" disabled={busy} onClick={submit} className="ui-btn ui-btn-primary">
              {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Cable className="h-3.5 w-3.5" />} 立即暴露
            </button>
          </div>
        </div>
      )}
    </Modal>
  )
}
