// Address and Caddy site helpers of 部署 (moved from the flagship's api.ts, contract v2).

export function isPrivateIP(addr?: string): boolean {
  if (!addr) return false
  const s = addr.trim()
  return (
    /^10\./.test(s) ||
    /^192\.168\./.test(s) ||
    /^172\.(1[6-9]|2\d|3[0-1])\./.test(s) ||
    /^127\./.test(s) ||
    s === 'localhost'
  )
}

export function getCaddyFileKey(dep: { project_slug?: string; service_name?: string; instance_name?: string }): string {
  const base = dep.project_slug || dep.service_name || 'app'
  const inst = (dep.instance_name || '')
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9_]+/g, '-')
    .replace(/^-|-$/g, '')
  return inst ? `${base}-${inst}` : base
}

export function getCaddyLiveUrl(dep: {
  caddy_enabled?: boolean
  host_address?: string
  caddy_config?: { mode?: string; listen_addr?: string; serve_static?: boolean; static_prefix?: string }
}): string | null {
  if (!dep.caddy_enabled || !dep.caddy_config) return null
  const raw = (dep.caddy_config.listen_addr || '').trim()
  const mode = dep.caddy_config.mode || 'domain'
  if (!raw) return null
  let base: string | null = null
  if (/^https?:\/\//i.test(raw)) {
    base = raw.replace(/\/+$/, '')
  } else if (mode === 'port') {
    if (raw.startsWith(':')) {
      base = dep.host_address ? `http://${dep.host_address}${raw}` : null
    } else {
      base = `http://${raw}`
    }
  } else if (mode === 'domain_http') {
    base = `http://${raw}`
  } else {
    base = `https://${raw}`
  }
  if (!base) return null
  const rawPrefix = (dep.caddy_config.static_prefix || '').trim().replace(/\/\*$/, '').replace(/\/+$/, '')
  if (dep.caddy_config.serve_static && rawPrefix && rawPrefix !== '/') {
    const cleanPrefix = rawPrefix.startsWith('/') ? rawPrefix : `/${rawPrefix}`
    return `${base}${cleanPrefix}/`
  }
  return base
}
