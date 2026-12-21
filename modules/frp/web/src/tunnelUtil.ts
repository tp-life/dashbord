import { isP2P, type FrpProxy, type FrpServer, type Overview } from './FrpPages'

/** What answers a tunnel: a local port ('') or an frpc plugin. */
export type FrpPlugin = '' | 'http2https' | 'static_file' | 'socks5' | 'http_proxy'

/** Advanced tunnel options as stored in options_json. */
export interface TunnelOptions {
  custom_domains?: string[]
  locations?: string[]
  http_user?: string
  host_header_rewrite?: string
  request_headers?: Record<string, string>
  plugin?: FrpPlugin
  plugin_path?: string
  plugin_strip_prefix?: string
  use_encryption?: boolean
  use_compression?: boolean
  bandwidth_limit?: string
  proxy_protocol_version?: string
  health_check_type?: string
  health_check_url?: string
  health_check_timeout?: number
  health_check_interval?: number
  health_check_max_failed?: number
}

export function tunnelOptions(p: Partial<FrpProxy>): TunnelOptions {
  try {
    return p.options_json ? JSON.parse(p.options_json) || {} : {}
  } catch {
    return {}
  }
}

/** Plugins for which frpc itself is the service: the tunnel has no local port. */
export const servesItself = (plugin?: string) => plugin === 'static_file' || plugin === 'socks5' || plugin === 'http_proxy'

/** The address visitors use for a tunnel. */
export function publicAddr(p: FrpProxy, srv?: FrpServer): string {
  if (!srv || isP2P(p.type) || p.type === 'visitor') return ''
  const opts = tunnelOptions(p)
  if (p.type === 'http' || p.type === 'https' || p.type === 'tcpmux') {
    if (Array.isArray(opts.custom_domains) && opts.custom_domains.length > 0) {
      return `${p.type === 'tcpmux' ? '' : 'https://'}${opts.custom_domains[0]}`
    }
    return srv.subdomain_host && p.subdomain ? `https://${p.subdomain}.${srv.subdomain_host}` : ''
  }
  const scheme = opts.plugin === 'socks5' ? 'socks5://' : opts.plugin === 'static_file' || opts.plugin === 'http_proxy' ? 'http://' : ''
  return `${scheme}${srv.addr}:${p.remote_port}`
}

/** Whether publicAddr is a page to open in the browser. */
export const opensInBrowser = (p: FrpProxy) => p.type === 'http' || (p.type === 'tcp' && tunnelOptions(p).plugin === 'static_file')

/** What a tunnel forwards to, as shown in lists. */
export function localTarget(p: FrpProxy): string {
  if (p.type === 'visitor') return `监听 ${p.local_ip}:${p.bind_port}`
  const o = tunnelOptions(p)
  if (o.plugin === 'static_file') return `文件夹 ${o.plugin_path || ''}`
  if (o.plugin === 'socks5') return 'SOCKS5 代理'
  if (o.plugin === 'http_proxy') return 'HTTP 代理'
  const host = p.local_ip.includes(':') ? `[${p.local_ip}]` : p.local_ip
  return `${o.plugin === 'http2https' ? 'https://' : ''}${host}:${p.local_port}`
}

/** Suggests the first free remote port of a server for a protocol (supports comma-separated multi-ranges & avoids live remote ports). */
export function suggestPort(
  ov: Overview,
  srv: FrpServer | undefined,
  type: string,
  selfId?: string,
  serverLive?: Record<string, { proxies?: { type: string; status: string; access?: string[] }[] }>,
): number {
  if (!srv) return 6000
  const ranges: [number, number][] = []
  if (srv.allow_ports) {
    for (const seg of srv.allow_ports.split(',')) {
      const part = seg.trim()
      if (!part) continue
      const [a, b] = part.split('-').map((x) => Number(x.trim()))
      if (Number.isFinite(a) && a > 0) {
        ranges.push([a, Number.isFinite(b) && b >= a ? b : a])
      }
    }
  }
  if (ranges.length === 0) ranges.push([6000, 65535])
  const clientIds = new Set(ov.clients.filter((c) => c.server_id === srv.id).map((c) => c.id))
  const used = new Set(ov.proxies.filter((p) => clientIds.has(p.client_id) && p.type === type && p.id !== selfId).map((p) => p.remote_port))
  // Also avoid remote ports currently occupied by other un-synced devices connected to this frps.
  for (const lp of serverLive?.[srv.id]?.proxies || []) {
    if (lp.status !== 'online' || lp.type !== type) continue
    for (const acc of lp.access || []) {
      const m = acc.match(/:(\d+)$/)
      if (m) used.add(Number(m[1]))
    }
  }
  for (const [lo, hi] of ranges) {
    for (let port = lo; port <= hi; port++) {
      if (!used.has(port) && port !== srv.bind_port && port !== srv.dashboard_port) return port
    }
  }
  return ranges[0][0]
}

/** base, or base-2, base-3... when taken. */
export function uniqueName(base: string, taken: Iterable<string>): string {
  const used = new Set([...taken].map((x) => x.toLowerCase()))
  if (!used.has(base)) return base
  for (let i = 2; ; i++) if (!used.has(`${base}-${i}`)) return `${base}-${i}`
}

const PASSWORD_CHARS = 'abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ23456789'

export function randomPassword(len = 16): string {
  const out: string[] = []
  const buf = new Uint8Array(64)
  // Rejection sampling keeps every character equally likely.
  const limit = 256 - (256 % PASSWORD_CHARS.length)
  while (out.length < len) {
    crypto.getRandomValues(buf)
    for (const b of buf) if (b < limit && out.length < len) out.push(PASSWORD_CHARS[b % PASSWORD_CHARS.length])
  }
  return out.join('')
}
