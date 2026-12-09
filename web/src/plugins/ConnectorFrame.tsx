import { useEffect, useState } from 'react'
import { ExternalLink, Loader2, MonitorX, RefreshCw } from 'lucide-react'
import { api } from '../api'
import { EmptyState } from '../ui/kit'
import type { DynamicConnectorInfo } from './types'

/*
 * iframe-mode external connectors (plan §3.4): the program's own pages, proxied under
 * /connectors-embed/<id>/<token>/ and shown in a sandbox without allow-same-origin, so they can
 * never reach the panel's API, cookies or storage. The token comes from
 * POST /api/connectors/dynamic/<id>/embed and is renewed on every reload.
 */

/** Same flags as the server's "Content-Security-Policy: sandbox" (never allow-same-origin). */
const SANDBOX = 'allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads allow-modals'

export function ConnectorFrame({ c }: { c: DynamicConnectorInfo }) {
  const [url, setUrl] = useState('')
  const [error, setError] = useState('')
  const [n, setN] = useState(0)
  useEffect(() => {
    let live = true
    setError('')
    api<{ url: string }>(`/api/connectors/dynamic/${encodeURIComponent(c.id)}/embed`, { method: 'POST' })
      .then((r) => live && setUrl(r.url))
      .catch((e: any) => live && setError(e.message || String(e)))
    return () => {
      live = false
    }
    // A new manifest revision, address or a manual reload opens a fresh embed session.
  }, [c.id, c.ui_nonce, c.effective_url, n])

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-9 shrink-0 items-center gap-1 border-b border-hairline px-2 text-xs text-muted sm:px-3">
        <span className="min-w-0 flex-1 truncate">{c.name} 自带的页面</span>
        <button type="button" className="ui-btn ui-btn-ghost ui-btn-sm" title="重新加载" aria-label="重新加载" onClick={() => setN((x) => x + 1)}>
          <RefreshCw className="h-3.5 w-3.5" />
          <span className="hidden sm:inline">重新加载</span>
        </button>
        {url && (
          <a className="ui-btn ui-btn-ghost ui-btn-sm" href={url} target="_blank" rel="noopener noreferrer" title="在新标签页打开" aria-label="在新标签页打开">
            <ExternalLink className="h-3.5 w-3.5" />
            <span className="hidden sm:inline">新标签页</span>
          </a>
        )}
      </div>
      <div className="relative min-h-0 flex-1">
        {error ? (
          <div className="mx-auto w-full max-w-3xl px-4 py-8 sm:px-6">
            <EmptyState
              icon={MonitorX}
              title="打不开它的页面"
              description={error}
              action={
                <button type="button" className="ui-btn" onClick={() => setN((x) => x + 1)}>
                  重试
                </button>
              }
            />
          </div>
        ) : url ? (
          <iframe
            key={url}
            src={url}
            title={c.name}
            sandbox={SANDBOX}
            referrerPolicy="no-referrer"
            allow="clipboard-write; fullscreen"
            className="absolute inset-0 h-full w-full border-0"
          />
        ) : (
          <div className="flex h-40 items-center justify-center text-muted">
            <Loader2 className="h-5 w-5 animate-spin" />
          </div>
        )}
      </div>
    </div>
  )
}

function isLoopback(host: string): boolean {
  return host === 'localhost' || host === '::1' || host === '[::1]' || host.startsWith('127.')
}

/** iframe-mode program that did not declare sub-path support: offer its own address instead. */
export function ConnectorDirectOpen({ c }: { c: DynamicConnectorInfo }) {
  let href = ''
  let remoteLoopback = false
  try {
    const u = new URL((c.iframe_path || '/').replace(/^\/+/, ''), c.effective_url.replace(/\/*$/, '/'))
    href = u.href
    remoteLoopback = isLoopback(u.hostname) && !isLoopback(window.location.hostname)
  } catch {
    /* no usable address */
  }
  return (
    <EmptyState
      icon={ExternalLink}
      title="这个程序不能嵌进面板"
      description={
        <>
          <p>它没有声明支持在子路径下运行（清单 ui.iframe_base_path_aware），嵌进来页面会出错，可以直接打开它自己的地址。</p>
          {remoteLoopback && <p className="mt-2">注意：它的地址是本机回环地址，只有在运行它的那台机器上才能打开。</p>}
        </>
      }
      action={
        href ? (
          <a className="ui-btn ui-btn-primary" href={href} target="_blank" rel="noopener noreferrer">
            <ExternalLink className="h-3.5 w-3.5" />
            直接打开
          </a>
        ) : undefined
      }
    />
  )
}
