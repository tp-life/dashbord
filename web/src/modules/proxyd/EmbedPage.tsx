import { useEffect, useState } from 'react'
import { ExternalLink, Laptop, Loader2 } from 'lucide-react'
import { api } from '../../api'
import { BASE, useAct, useProxydGet } from './shared'

/**
 * Embeds one page of proxyd's own console (remote access / remote desktop) inside dashbord.
 * The console is served by dashbord's single-sign-on proxy on a sibling port, so no extra login is
 * needed; when that proxy is unreachable from this browser it falls back to proxyd's own address.
 */
export function EmbedPage({ hash, title }: { hash: string; title: string }) {
  // proxyd redirects pages of a disabled module to its module manager; offer to enable it here instead.
  const mods = useProxydGet<{ id: string; enabled: boolean }[] | null>('/modules', true)
  const { busy, act } = useAct(mods.load)
  const remote = mods.data?.find((m) => m.id === 'remote')
  const [url, setUrl] = useState<{ url: string; sso: boolean } | null>(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    api<{ url: string; sso: boolean }>(`${BASE}/console`)
      .then(setUrl)
      .catch((e) => setErr(e.message))
  }, [])

  if (err) return <div className="rounded-xl border border-rose-500/30 bg-rose-500/5 p-4 text-xs text-rose-200">{err}</div>
  if (!url || (!mods.data && !mods.err)) return <Loader2 className="h-5 w-5 animate-spin text-slate-500" />
  if (remote && !remote.enabled) {
    return (
      <div className="ui-card flex items-start justify-between gap-4 p-5 text-xs">
        <div className="flex items-start gap-3">
          <Laptop className="mt-0.5 h-5 w-5 shrink-0 text-sky-400" />
          <div>
            <div className="text-sm font-semibold text-slate-100">proxyd 的远程访问模块未启用</div>
            <div className="mt-1 text-slate-400">远程访问提供 tailcat 隧道、SSH / SFTP、端口转发、Web 终端与远程桌面，与代理功能相互独立。启用后即可在这里使用{title}。</div>
          </div>
        </div>
        <button
          type="button"
          disabled={busy === 'remote-on'}
          onClick={() => act('remote-on', 'POST', '/modules/remote', { enabled: true }, '远程访问模块已启用')}
          className="inline-flex shrink-0 items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-2 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
        >
          {busy === 'remote-on' && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 启用远程访问
        </button>
      </div>
    )
  }
  const src = `${url.url.replace(/\/$/, '')}/?embed=1#${hash}`
  return (
    <div className="-m-2 flex h-[calc(100vh-7rem)] flex-col gap-2">
      <div className="flex items-center justify-between text-xs text-slate-500">
        <span>
          {title} · 由 proxyd 提供{!url.sso && '（当前访问方式无法单点登录，可能需要输入 api-secret）'}
        </span>
        <a href={src} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-slate-400 hover:text-slate-200">
          <ExternalLink className="h-3.5 w-3.5" /> 新窗口打开
        </a>
      </div>
      <iframe key={hash} src={src} title={title} className="min-h-0 flex-1 rounded-xl border border-slate-800 bg-white" />
    </div>
  )
}
