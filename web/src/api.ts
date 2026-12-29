/** Fired on window when a request finds the panel session gone; the shell re-checks auth and shows the lock screen. */
export const AUTH_LOST_EVENT = 'dashbord:auth-lost'

/**
 * Default timeout for reads. Writes (deploy, install, build, AI…) may legitimately run long and get
 * none unless the caller passes `timeoutMs`.
 */
export const DEFAULT_GET_TIMEOUT_MS = 60_000

export interface ApiInit extends RequestInit {
  /** Abort after this many ms (0 = never). Defaults to DEFAULT_GET_TIMEOUT_MS for GET, none otherwise. */
  timeoutMs?: number
}

export type ApiError = Error & { status?: number; timeout?: boolean; /** Machine-readable reason sent by some endpoints. */ code?: string }

export async function api<T>(path: string, init?: ApiInit): Promise<T> {
  const { timeoutMs: rawTimeout, ...reqInit } = init || {}
  // 点击登出后立即通知各模块关闭本机身份，即使服务已断开也不继续显示本机副本。
  if (path === '/api/auth/logout') window.dispatchEvent(new Event('dashbord:logout'))
  const method = (reqInit.method || 'GET').toUpperCase()
  const timeoutMs = rawTimeout ?? (method === 'GET' ? DEFAULT_GET_TIMEOUT_MS : 0)

  // Combine the caller's signal (if any) with our timeout.
  let timer: ReturnType<typeof setTimeout> | undefined
  let timedOut = false
  let signal = reqInit.signal ?? undefined
  if (timeoutMs > 0) {
    const ctl = new AbortController()
    timer = setTimeout(() => {
      timedOut = true
      ctl.abort()
    }, timeoutMs)
    const outer = reqInit.signal
    if (outer) {
      if (outer.aborted) ctl.abort(outer.reason)
      else outer.addEventListener('abort', () => ctl.abort(outer.reason), { once: true })
    }
    signal = ctl.signal
  }

  let res: Response
  let text: string
  try {
    res = await fetch(path, {
      ...reqInit,
      signal,
      headers: {
        ...(reqInit.body instanceof FormData ? {} : { 'Content-Type': 'application/json' }),
        ...(reqInit.headers || {}),
      },
    })
    text = await res.text()
  } catch (e) {
    if (timedOut) {
      const err = new Error(`请求超时（${Math.round(timeoutMs / 1000)} 秒未响应）`) as ApiError
      err.timeout = true
      throw err
    }
    throw e
  } finally {
    if (timer !== undefined) clearTimeout(timer)
  }

  let data: any = null
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = { error: text }
    }
  }
  if (!res.ok) {
    // Only the panel's own auth middleware sets auth_required; a wrong login password or a 401
    // relayed from an external tool's API must not lock the panel.
    if (res.status === 401 && data?.auth_required) {
      window.dispatchEvent(new Event(AUTH_LOST_EVENT))
    }
    const err = new Error(data?.error || `HTTP ${res.status}`) as ApiError
    err.status = res.status
    if (typeof data?.code === 'string') err.code = data.code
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

