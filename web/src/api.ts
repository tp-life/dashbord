export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    headers: {
      ...(init?.body instanceof FormData ? {} : { 'Content-Type': 'application/json' }),
      ...(init?.headers || {}),
    },
  })
  const text = await res.text()
  let data: any = null
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = { error: text }
    }
  }
  if (!res.ok) {
    const err = new Error(data?.error || `HTTP ${res.status}`) as Error & { status?: number }
    err.status = res.status
    throw err
  }
  return data as T
}

export function wsUrl(path: string): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
  return `${proto}//${window.location.host}${path}`
}

export function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB']
  let i = 0
  let v = bytes
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`
}

export function formatTime(iso?: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', { hour12: false })
}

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
  caddy_config?: { mode?: string; listen_addr?: string }
}): string | null {
  if (!dep.caddy_enabled || !dep.caddy_config) return null
  const raw = (dep.caddy_config.listen_addr || '').trim()
  const mode = dep.caddy_config.mode || 'domain'
  if (!raw) return null
  if (/^https?:\/\//i.test(raw)) return raw
  if (mode === 'port') {
    if (raw.startsWith(':')) {
      return dep.host_address ? `http://${dep.host_address}${raw}` : null
    }
    return `http://${raw}`
  }
  if (mode === 'domain_http') {
    return `http://${raw}`
  }
  return `https://${raw}`
}
