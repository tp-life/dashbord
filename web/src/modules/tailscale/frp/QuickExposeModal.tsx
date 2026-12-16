import { useCallback, useEffect, useMemo, useState } from 'react'
import { AlertTriangle, ArrowLeft, Cable, CheckCircle2, ExternalLink, Globe, Loader2, RefreshCw, Shuffle } from 'lucide-react'
import { api } from '../../../api'
import { useShell } from '../../../shell/context'
import { openLink } from '../../../shell/live'
import { Switch } from '../../../ui/forms'
import { Notice, Segmented, Tag } from '../../../ui/kit'
import { CopyText } from './ConnectGuide'
import { type FrpClient, type FrpProxy, type Overview, Modal, serverLabel } from './FrpPages'
import { publicAddr, randomPassword, suggestPort, uniqueName, type TunnelOptions } from './tunnelUtil'

const WEB_PORTS = new Set([80, 3000, 3001, 4173, 5000, 5173, 8000, 8080, 8888, 9000])

/** A web service running on this machine (GET /api/frp/local/web). */
interface LocalWeb {
  port: number
  ip: string
  scheme: 'http' | 'https'
  process?: string
  dir?: string
  title?: string
  status: number
  dev_server?: boolean
  self?: boolean
}

interface Target {
  port: number
  ip: string
  name: string
  web?: LocalWeb
}

export interface QuickExposeProps {
  open: boolean
  defaultName?: string
  /** Left out: the user picks one of the web services running on this machine. */
  localPort?: number
  localIP?: string
  hostId?: string // empty = local machine
  onClose: () => void
  onExposed?: (addr: string, proxy: FrpProxy) => void
}

function slugOf(s: string): string {
  return s
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 24)
    .replace(/-+$/, '')
}

const hostPort = (ip: string, port: number) => `${ip.includes(':') ? `[${ip}]` : ip}:${port}`
const isLoopback = (ip: string) => ip === 'localhost' || ip === '::1' || ip === '0.0.0.0' || ip.startsWith('127.')

/** Pages people open, as opposed to internal APIs that answer 401 / 404 without a title. */
const looksLikePage = (w: LocalWeb) => Boolean(w.dev_server || w.title || w.status < 400)

function webName(w: LocalWeb): string {
  // "node" says nothing about the service; its folder does.
  return slugOf(w.dir || '') || slugOf(w.title || '') || slugOf(w.process || '') || `web-${w.port}`
}

interface Outcome {
  addr: string
  href: string
  proxy: FrpProxy
  warning?: string
  user?: string
  pass?: string
  managed: boolean
}

type LiveState = { state: 'checking' | 'online' | 'error' | 'unknown'; message?: string }

/** Lightweight modal that publishes a web service (or any TCP port) of this machine through FRP. */
export function QuickExposeModal({ open, defaultName = '', localPort, localIP = '127.0.0.1', hostId = '', onClose, onExposed }: QuickExposeProps) {
  const { notify } = useShell()
  const [ov, setOv] = useState<Overview | null>(null)
  const [loading, setLoading] = useState(false)
  const [webs, setWebs] = useState<LocalWeb[] | null>(null)
  const [scanErr, setScanErr] = useState('')
  const [scanning, setScanning] = useState(false)
  const [manualPort, setManualPort] = useState('')
  const [showRest, setShowRest] = useState(false)
  const [target, setTarget] = useState<Target | null>(null)
  const [serverId, setServerId] = useState('')
  const [type, setType] = useState<'http' | 'tcp'>('tcp')
  const [name, setName] = useState('')
  const [subdomain, setSubdomain] = useState('')
  const [remotePort, setRemotePort] = useState('')
  const [devCompat, setDevCompat] = useState(false)
  const [protect, setProtect] = useState(false)
  const [user, setUser] = useState('admin')
  const [pass, setPass] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [result, setResult] = useState<Outcome | null>(null)
  const [live, setLive] = useState<LiveState>({ state: 'checking' })

  const picking = localPort === undefined
  const onThisMachine = useCallback((c: FrpClient) => (hostId ? c.host_id === hostId : c.local), [hostId])

  const scan = useCallback(async () => {
    setScanning(true)
    setScanErr('')
    try {
      const r = await api<{ services: LocalWeb[] }>('/api/frp/local/web')
      setWebs(r.services)
      return r.services
    } catch (e: any) {
      setScanErr(e.message)
      return []
    } finally {
      setScanning(false)
    }
  }, [])

  /** Fills the form for a target on a server. */
  const choose = useCallback(
    (data: Overview, t: Target, sid: string) => {
      const srv = data.servers.find((s) => s.id === sid)
      const onServer = new Set(data.clients.filter((c) => c.server_id === sid).map((c) => c.id))
      const mine = new Set(data.clients.filter((c) => onThisMachine(c) && c.server_id === sid).map((c) => c.id))
      const base = slugOf(t.name) || `svc-${t.port}`
      setTarget(t)
      setServerId(sid)
      setName(uniqueName(base, data.proxies.filter((p) => mine.has(p.client_id)).map((p) => p.name)))
      setSubdomain(uniqueName(base, data.proxies.filter((p) => onServer.has(p.client_id)).map((p) => p.subdomain)))
      setType(srv?.subdomain_host && (t.web || WEB_PORTS.has(t.port)) ? 'http' : 'tcp')
      setRemotePort(String(suggestPort(data, srv, 'tcp')))
      setDevCompat(Boolean(t.web?.dev_server))
      setProtect(Boolean(t.web?.self))
      setPass(randomPassword())
      setErr('')
    },
    [onThisMachine],
  )

  useEffect(() => {
    if (!open) return
    let stale = false
    setResult(null)
    setTarget(null)
    setErr('')
    setWebs(null)
    setLoading(true)
    api<Overview>('/api/frp/overview')
      .then((data) => {
        if (stale) return
        setOv(data)
        const sid = data.clients.find(onThisMachine)?.server_id || data.servers[0]?.id || ''
        setServerId(sid)
        if (localPort !== undefined) choose(data, { port: localPort, ip: localIP, name: defaultName }, sid)
        if (hostId || data.local_unsupported || data.servers.length === 0) return
        // For a given port the scan only adds what is known about it (address, HTTPS, dev server).
        void scan().then((list) => {
          const w = list.find((x) => x.port === localPort)
          if (stale || !w || !isLoopback(localIP)) return
          setTarget((t) => (t && t.port === w.port ? { ...t, ip: w.ip, web: w } : t))
          if (w.dev_server) setDevCompat(true)
          if (w.self) setProtect(true)
        })
      })
      .catch((e: any) => !stale && setErr(e.message))
      .finally(() => !stale && setLoading(false))
    return () => {
      stale = true
    }
  }, [open, defaultName, localPort, localIP, hostId, onThisMachine, choose, scan])

  // "Saved" is not "reachable": frps may still refuse the port or subdomain.
  useEffect(() => {
    if (!result) return
    let stop = false
    setLive({ state: 'checking' })
    const { proxy } = result
    const run = async () => {
      let last = ''
      for (let i = 0; i < 8 && !stop; i++) {
        await new Promise((r) => window.setTimeout(r, i === 0 ? 500 : 1300))
        try {
          const l = await api<{ proxies?: { name: string; status: string; err: string }[]; error?: string }>(`/api/frp/clients/${proxy.client_id}/live`)
          const s = l.proxies?.find((x) => x.name === proxy.name || x.name.endsWith(`.${proxy.name}`))
          if (s?.status === 'running') {
            if (!stop) setLive({ state: 'online' })
            return
          }
          if (s?.err) {
            if (!stop) setLive({ state: 'error', message: s.err })
            return
          }
          last = l.error || ''
        } catch (e: any) {
          last = e.message
        }
      }
      if (!stop) setLive({ state: 'unknown', message: last })
    }
    void run()
    return () => {
      stop = true
    }
  }, [result])

  const server = useMemo(() => ov?.servers.find((s) => s.id === serverId), [ov, serverId])
  // Only a client of the chosen server will do: any other would publish the tunnel elsewhere.
  const client = useMemo(() => ov?.clients.find((c) => onThisMachine(c) && c.server_id === serverId), [ov, onThisMachine, serverId])
  const hasOtherClient = Boolean(ov?.clients.some(onThisMachine)) && !client

  if (!open) return null

  const exposedAs = (port: number): string => {
    if (!ov) return ''
    for (const p of ov.proxies) {
      const c = ov.clients.find((x) => x.id === p.client_id)
      if (!c?.local || !p.enabled || p.type === 'visitor' || p.local_port !== port || !isLoopback(p.local_ip)) continue
      return publicAddr(p, ov.servers.find((s) => s.id === c.server_id)) || p.name
    }
    return ''
  }

  const submit = async () => {
    if (!ov || !server || !target) return
    const https = target.web?.scheme === 'https'
    if (type === 'http' && protect && (!user.trim() || !pass)) {
      setErr('请填写访问用户名和密码，或关闭访问密码')
      return
    }
    setBusy(true)
    setErr('')
    try {
      let clientId = client?.id || ''
      if (!clientId) {
        if (hostId) throw new Error(`该机器没有连接到 ${serverLabel(server)} 的 frpc，请先在「组网 · 客户端」中安装`)
        if (ov.local_unsupported) throw new Error(ov.local_unsupported)
        const installed = await api<{ client: { id: string } }>('/api/frp/clients/local', {
          method: 'POST',
          body: JSON.stringify({ server_id: server.id, create_new: hasOtherClient }),
        })
        clientId = installed.client.id
        // A retry after a failed tunnel must reuse the client installed here.
        setOv(await api<Overview>('/api/frp/overview'))
      }
      const opts: TunnelOptions = {}
      if (type === 'http') {
        if (devCompat) opts.host_header_rewrite = 'localhost'
        if (https) opts.plugin = 'http2https'
        if (protect) opts.http_user = user.trim()
      }
      const res = await api<{ proxy: FrpProxy; warning?: string }>('/api/frp/proxies', {
        method: 'POST',
        body: JSON.stringify({
          client_id: clientId,
          name: name.trim(),
          type,
          local_ip: target.ip,
          local_port: target.port,
          enabled: true,
          subdomain: type === 'http' ? subdomain.trim() : '',
          remote_port: type === 'tcp' ? Number(remotePort) || 0 : 0,
          options_json: JSON.stringify(opts),
          http_pass: type === 'http' && protect ? pass : '',
        }),
      })
      const addr = publicAddr(res.proxy, server)
      setResult({
        addr,
        href: type === 'http' ? addr : target.web ? `${target.web.scheme}://${addr}` : '',
        proxy: res.proxy,
        warning: res.warning,
        ...(type === 'http' && protect ? { user: user.trim(), pass } : {}),
        managed: server.managed,
      })
      if (res.warning) notify(res.warning, true)
      onExposed?.(addr, res.proxy)
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setBusy(false)
    }
  }

  const goTo = (tab: string) => {
    onClose()
    openLink({ module: 'network', tab })
  }

  let body: React.ReactNode
  if (loading) {
    body = (
      <div className="flex items-center justify-center py-8">
        <Loader2 className="h-5 w-5 animate-spin text-muted" />
      </div>
    )
  } else if (result) {
    body = (
      <div className="space-y-3">
        <div className="rounded-lg border border-hairline bg-surface p-3.5">
          {live.state === 'checking' && (
            <div className="flex items-center gap-1.5 text-[13px] font-medium text-body">
              <Loader2 className="h-4 w-4 animate-spin" /> 隧道已保存，正在确认服务端是否接受…
            </div>
          )}
          {live.state === 'online' && (
            <div className="flex items-center gap-1.5 text-[13px] font-medium text-tone-ok">
              <CheckCircle2 className="h-4 w-4" /> 隧道已在线
            </div>
          )}
          {live.state === 'error' && (
            <div className="flex items-start gap-1.5 text-[13px] font-medium text-tone-error">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" /> <span>服务端拒绝了这条隧道：{live.message}</span>
            </div>
          )}
          {live.state === 'unknown' && (
            <div className="flex items-start gap-1.5 text-[13px] font-medium text-tone-warn">
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
              <span>隧道已保存，但还没确认上线{live.message ? `：${live.message}` : '，请到隧道页查看状态'}</span>
            </div>
          )}
          <div className="mt-2 flex items-center justify-between gap-2 rounded bg-canvas px-2.5 py-2 font-mono text-[12.5px]">
            <span className="truncate">{result.href || result.addr}</span>
            <div className="flex shrink-0 items-center gap-1">
              <CopyText text={result.href || result.addr} label="复制" />
              {result.href && (
                <a href={result.href} target="_blank" rel="noreferrer" className="rounded p-1 text-tone-info hover:bg-surface-strong" title="打开">
                  <ExternalLink className="h-3.5 w-3.5" />
                </a>
              )}
            </div>
          </div>
          {result.pass && (
            <div className="mt-2 flex items-center justify-between gap-2 rounded bg-canvas px-2.5 py-2 font-mono text-[12.5px]">
              <span className="truncate">
                {result.user} / {result.pass}
              </span>
              <CopyText text={result.pass} label="复制密码" />
            </div>
          )}
          {result.pass && <div className="mt-1 text-[11.5px] text-muted">密码只在这里显示一次，忘记后可在隧道编辑里重设。</div>}
          {result.warning && <div className="mt-2 text-[11.5px] text-tone-warn">{result.warning}</div>}
          {result.proxy.type === 'http' && !result.managed && (
            <div className="mt-2 text-[11.5px] text-muted">该服务端不是由 Dashbord 部署的，能否用 HTTPS 访问取决于它前面的反向代理；打不开时可试 http:// 加服务端的 HTTP 端口。</div>
          )}
        </div>
        <div className="flex justify-between pt-1">
          <button type="button" onClick={() => goTo('frp-tunnels')} className="ui-btn">
            <Cable className="h-3.5 w-3.5" /> 去组网 · 隧道管理
          </button>
          <button type="button" onClick={onClose} className="ui-btn ui-btn-primary">
            完成
          </button>
        </div>
      </div>
    )
  } else if (!ov) {
    body = <Notice tone="error">{err || '无法读取 frp 数据'}</Notice>
  } else if (ov.servers.length === 0) {
    body = (
      <div className="space-y-3">
        <Notice tone="info">还没有配置 FRP 服务端（frps），请先到「组网 · 服务端」安装或添加一台 frps。</Notice>
        <div className="flex justify-end gap-2">
          <button type="button" onClick={onClose} className="ui-btn">
            取消
          </button>
          <button type="button" onClick={() => goTo('frp-servers')} className="ui-btn ui-btn-primary">
            去添加服务端
          </button>
        </div>
      </div>
    )
  } else if (!target) {
    const port = Number(manualPort)
    const portOK = Number.isInteger(port) && port > 0 && port < 65536
    const pickManual = () => portOK && choose(ov, { port, ip: '127.0.0.1', name: `web-${port}`, web: webs?.find((w) => w.port === port) }, serverId)
    // Dev servers first, Dashbord itself last.
    const rank = (w: LocalWeb) => (w.self ? 2 : w.dev_server ? 0 : 1)
    const pages = (webs || []).filter(looksLikePage).sort((a, b) => rank(a) - rank(b) || a.port - b.port)
    const rest = (webs || []).filter((w) => !looksLikePage(w))
    body = (
      <div className="space-y-3">
        <div className="flex items-center justify-between">
          <span className="text-[12px] text-muted">选择正在这台机器上运行的 Web 服务</span>
          <button type="button" className="ui-btn h-7 px-2" disabled={scanning} onClick={() => void scan()}>
            <RefreshCw className={`h-3.5 w-3.5 ${scanning ? 'animate-spin' : ''}`} /> 刷新
          </button>
        </div>
        {scanErr && <Notice tone="error">{scanErr}</Notice>}
        {!webs && !scanErr ? (
          <div className="flex items-center justify-center gap-2 py-8 text-muted">
            <Loader2 className="h-4 w-4 animate-spin" /> 正在查找本机的 Web 服务…
          </div>
        ) : webs && webs.length === 0 ? (
          <div className="rounded-lg border border-dashed border-hairline p-5 text-center text-muted">没有发现正在运行的 Web 服务。启动后点「刷新」，或在下面直接填端口。</div>
        ) : (
          <div className="max-h-[46dvh] space-y-1.5 overflow-y-auto">
            {[...pages, ...(showRest ? rest : [])].map((w) => {
              const exposed = exposedAs(w.port)
              return (
                <button
                  key={w.port}
                  type="button"
                  onClick={() => choose(ov, { port: w.port, ip: w.ip, name: webName(w), web: w }, serverId)}
                  className="flex w-full items-center gap-3 rounded-lg border border-hairline-soft px-3 py-2 text-left hover:bg-surface"
                >
                  <Globe className="h-4 w-4 shrink-0 text-muted" />
                  <span className="min-w-0 flex-1">
                    <span className="flex items-center gap-1.5">
                      <span className="truncate text-[13px] font-medium text-ink">{w.title || w.dir || w.process || `端口 ${w.port}`}</span>
                      {w.self && <Tag>Dashbord 自身</Tag>}
                      {w.dev_server && <Tag>开发服务器</Tag>}
                    </span>
                    <span className="block truncate text-[11.5px] text-muted">
                      {[w.process, w.dir].filter(Boolean).join(' · ') || '系统或容器进程'}
                      {exposed && <span className="text-tone-ok"> · 已暴露：{exposed}</span>}
                    </span>
                  </span>
                  <span className="shrink-0 font-mono text-[12px] text-body">
                    {w.scheme === 'https' ? 'https ' : ''}:{w.port}
                  </span>
                </button>
              )
            })}
            {rest.length > 0 && (
              <button type="button" className="px-1 py-1 text-[12px] text-tone-info hover:underline" onClick={() => setShowRest((v) => !v)}>
                {showRest ? '收起' : `显示其余 ${rest.length} 个端口（返回错误或没有标题，多为程序内部接口）`}
              </button>
            )}
          </div>
        )}
        <div className="flex items-center gap-2 border-t border-hairline-soft pt-3">
          <span className="shrink-0 text-[12px] text-muted">其他端口</span>
          <input
            value={manualPort}
            onChange={(e) => setManualPort(e.target.value.trim())}
            onKeyDown={(e) => e.key === 'Enter' && pickManual()}
            inputMode="numeric"
            placeholder="例如 3000"
            aria-label="其他端口"
            className="ui-input w-32 font-mono"
          />
          <button type="button" className="ui-btn" disabled={!portOK} onClick={pickManual}>
            下一步
          </button>
        </div>
      </div>
    )
  } else {
    const root = server?.subdomain_host
    body = (
      <div className="space-y-3">
        {err && <Notice tone="error">{err}</Notice>}
        {target.web?.self && (
          <Notice tone="error">
            这是 Dashbord 自己的页面。暴露后，任何拿到地址的人都可能尝试登录并操作这台机器；请务必设置访问密码，更推荐用 Tailscale 或「服务器模式」远程访问。
          </Notice>
        )}
        <div>
          <label className="mb-1 block text-[12px] font-medium text-ink">目标服务端（frps）</label>
          <select value={serverId} onChange={(e) => choose(ov, target, e.target.value)} className="ui-select">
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
            options={[...(root ? [{ value: 'http' as const, label: 'HTTPS 子域名' }] : []), { value: 'tcp' as const, label: 'TCP 公网端口' }]}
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
              <input value={subdomain} onChange={(e) => setSubdomain(e.target.value.toLowerCase())} className="ui-input font-mono" />
              <div className="mt-1 truncate font-mono text-[11px] text-muted">
                https://{subdomain || '…'}.{root}
              </div>
            </div>
          ) : (
            <div>
              <label className="mb-1 block text-[12px] font-medium text-ink">远端公网端口</label>
              <input value={remotePort} onChange={(e) => setRemotePort(e.target.value)} className="ui-input font-mono" />
              <div className="mt-1 truncate font-mono text-[11px] text-muted">
                {server?.addr}:{remotePort || '…'}
              </div>
            </div>
          )}
        </div>

        {type === 'http' ? (
          <div className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft px-3">
            <div className="flex items-center justify-between gap-4 py-2.5">
              <div>
                <div className="text-[12px] font-medium text-ink">兼容开发服务器</div>
                <div className="text-[11.5px] text-muted">让服务以为访问的是 localhost，解决 Vite 等提示「host is not allowed」。依赖真实域名的应用请关闭。</div>
              </div>
              <Switch label="兼容开发服务器" checked={devCompat} onChange={setDevCompat} />
            </div>
            <div className="py-2.5">
              <div className="flex items-center justify-between gap-4">
                <div>
                  <div className="text-[12px] font-medium text-ink">访问密码</div>
                  <div className="text-[11.5px] text-muted">打开页面前先要求输入用户名和密码。不开启时，知道地址的人都能访问。</div>
                </div>
                <Switch label="访问密码" checked={protect} onChange={setProtect} />
              </div>
              {protect && (
                <div className="mt-2 flex items-center gap-2">
                  <input value={user} onChange={(e) => setUser(e.target.value)} className="ui-input w-32 font-mono" aria-label="访问用户名" autoComplete="off" />
                  <input value={pass} onChange={(e) => setPass(e.target.value)} className="ui-input font-mono" aria-label="访问密码内容" autoComplete="off" />
                  <button type="button" className="ui-icon-btn shrink-0" title="重新生成" aria-label="重新生成密码" onClick={() => setPass(randomPassword())}>
                    <Shuffle className="h-4 w-4" />
                  </button>
                </div>
              )}
            </div>
          </div>
        ) : (
          <Notice tone="warn">
            {target.web?.scheme === 'https' ? 'TCP 端口对公网直接开放，无法加访问密码。' : 'TCP 端口对公网直接开放，网页内容以明文传输，也无法加访问密码。'}
            {root ? '有域名时建议用 HTTPS 子域名。' : '为服务端配置子域名根域后，可以改用带证书和密码的 HTTPS 子域名。'}
          </Notice>
        )}

        {!client && !hostId && !ov.local_unsupported && (
          <Notice tone="info">
            {hasOtherClient
              ? '本机的 frpc 连接的是另一台服务端；确认后会再安装一个独立的 frpc 实例连接所选服务端，原有隧道不受影响。'
              : '本机尚未安装 frpc，确认后会自动安装并启用该隧道，首次需要下载，可能要一点时间。'}
          </Notice>
        )}

        <div className="flex justify-between gap-2 pt-1">
          {picking ? (
            <button type="button" onClick={() => setTarget(null)} disabled={busy} className="ui-btn">
              <ArrowLeft className="h-3.5 w-3.5" /> 重新选择
            </button>
          ) : (
            <span />
          )}
          <div className="flex gap-2">
            <button type="button" onClick={onClose} disabled={busy} className="ui-btn">
              取消
            </button>
            <button type="button" disabled={busy || !server || !name.trim()} onClick={submit} className="ui-btn ui-btn-primary">
              {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Cable className="h-3.5 w-3.5" />} {busy && !client ? '正在安装 frpc…' : '立即暴露'}
            </button>
          </div>
        </div>
      </div>
    )
  }

  return (
    <Modal title={target ? `暴露 ${hostPort(target.ip, target.port)}` : '暴露本地 Web'} onClose={busy ? () => {} : onClose}>
      {body}
    </Modal>
  )
}
