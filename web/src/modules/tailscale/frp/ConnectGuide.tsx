import { useState } from 'react'
import { Check, ChevronDown, ChevronRight, Copy, ExternalLink, Eye, Loader2 } from 'lucide-react'
import { api } from '../../../api'
import { Pill } from '../../../ui/kit'
import type { FrpServer, ServerLive } from './FrpPages'
import { copyText } from '../../../ui/clipboard'

export function CopyText({ text, label, className }: { text: string; label?: string; className?: string }) {
  const [done, setDone] = useState(false)
  return (
    <button
      type="button"
      title={label || '复制'}
      className={`inline-flex items-center gap-1 rounded p-1 text-muted hover:bg-surface-strong hover:text-ink ${className || ''}`}
      onClick={() => {
        void copyText(text).then((ok) => {
          if (!ok) return
          setDone(true)
          window.setTimeout(() => setDone(false), 1200)
        })
      }}
    >
      {done ? <Check className="h-3.5 w-3.5 text-tone-ok" /> : <Copy className="h-3.5 w-3.5" />}
      {label && <span className="text-[11px]">{done ? '已复制' : label}</span>}
    </button>
  )
}

/** Every tunnel the frps knows about, with the address visitors use. */
export function ServerProxyList({ live }: { live: ServerLive }) {
  const list = [...(live.proxies || [])].sort((a, b) => (a.status === b.status ? a.name.localeCompare(b.name) : a.status === 'online' ? -1 : 1))
  if (list.length === 0) return <div className="text-[12px] text-muted">还没有客户端在这个服务端上注册隧道。</div>
  return (
    <div className="overflow-x-auto rounded-lg border border-hairline-soft">
      <table className="w-full text-[13px]">
        <thead className="bg-surface text-left text-[12px] text-muted">
          <tr>
            <th className="px-3 py-1.5 font-medium">隧道（客户端.名称）</th>
            <th className="px-3 py-1.5 font-medium">类型</th>
            <th className="px-3 py-1.5 font-medium">状态</th>
            <th className="px-3 py-1.5 font-medium">外网访问地址</th>
          </tr>
        </thead>
        <tbody>
          {list.map((p) => (
            <tr key={`${p.type}-${p.name}`} className="border-t border-hairline-soft">
              <td className="px-3 py-1.5 font-mono">{p.name}</td>
              <td className="px-3 py-1.5 font-mono uppercase text-muted">{p.type}</td>
              <td className="px-3 py-1.5">
                <Pill tone={p.status === 'online' ? 'ok' : 'neutral'} dot>
                  {p.status === 'online' ? '在线' : '离线'}
                </Pill>
              </td>
              <td className="px-3 py-1.5">
                {p.access?.length ? (
                  <div className="flex flex-col gap-0.5">
                    {p.access.map((a) => (
                      <span key={a} className="flex items-center gap-1 font-mono">
                        {a.startsWith('http') ? (
                          <a href={a} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 text-tone-info hover:underline">
                            {a} <ExternalLink className="h-3 w-3" />
                          </a>
                        ) : (
                          <span>{a}</span>
                        )}
                        <CopyText text={a} />
                      </span>
                    ))}
                  </div>
                ) : (
                  <span className="text-muted">—</span>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

/** How to point a client (e.g. this Mac) at the server and how HTTP domains work on it. */
export function ConnectGuide({ s, live }: { s: FrpServer; live?: ServerLive }) {
  const [open, setOpen] = useState(false)
  const [token, setToken] = useState('')
  const [loading, setLoading] = useState(false)
  const [err, setErr] = useState('')

  const info = live?.info
  const caddyRoot = s.managed && s.subdomain_host ? s.subdomain_host : ''
  const root = caddyRoot || info?.subdomainHost || ''
  const vhost = info?.vhostHTTPPort || (caddyRoot ? 0 : s.vhost_http_port) || 0
  const vhostHttps = info?.vhostHTTPSPort || 0
  const firstPort = Number((s.allow_ports || '6000').split(/[,-]/)[0]) || 6000
  const port = (p: number, dflt: number) => (p && p !== dflt ? `:${p}` : '')

  const reveal = async () => {
    setLoading(true)
    setErr('')
    try {
      setToken((await api<{ token: string }>(`/api/frp/servers/${s.id}/token`)).token)
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setLoading(false)
    }
  }

  const httpBlock = root
    ? `
# HTTP 隧道（子域名）：${caddyRoot ? `https://web.${root}` : `http://web.${root}${port(vhost, 80)}`}
[[proxies]]
name = "web"
type = "http"
localPort = 3000
subdomain = "web"
`
    : vhost
      ? `
# HTTP 隧道（自己的域名，需把该域名解析到 ${s.addr}）：http://app.example.com${port(vhost, 80)}
[[proxies]]
name = "web"
type = "http"
localPort = 3000
customDomains = ["app.example.com"]
`
      : ''

  const example = `serverAddr = "${s.addr}"
serverPort = ${s.bind_port}
auth.token = "${token || '<点击上方「显示 Token」后填入>'}"

# TCP 隧道：外网用 ${s.addr}:${firstPort} 访问本机 22 端口（SSH）
[[proxies]]
name = "ssh"
type = "tcp"
localIP = "127.0.0.1"
localPort = 22
remotePort = ${firstPort}
${httpBlock}`

  return (
    <div className="rounded-lg border border-hairline-soft">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className="flex w-full items-center gap-1.5 px-3 py-2 text-left text-[13px] font-medium text-ink"
      >
        {open ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}
        客户端如何连接 · 域名怎么用
      </button>
      {open && (
        <div className="space-y-3 border-t border-hairline-soft px-3 py-3 text-[13px] leading-relaxed text-body">
          <div>
            <b>最简单：</b>到「客户端」页添加本机 frpc（Mac/Linux），或「导入本机配置」沿用你已有的 frpc 配置。之后在「隧道」页用表单添加隧道，Dashbord
            会自动写配置并重载。
          </div>
          <div className="grid gap-1.5 sm:grid-cols-[auto_1fr]">
            <span className="text-muted">服务端地址</span>
            <span className="flex items-center gap-1 font-mono">
              {s.addr}:{s.bind_port} <CopyText text={`${s.addr}:${s.bind_port}`} />
            </span>
            <span className="text-muted">Token</span>
            <span className="flex items-center gap-1 font-mono">
              {token ? (
                <>
                  {token} <CopyText text={token} />
                </>
              ) : (
                <button type="button" className="inline-flex items-center gap-1 text-tone-info hover:underline" onClick={reveal} disabled={loading}>
                  {loading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Eye className="h-3.5 w-3.5" />} 显示 Token
                </button>
              )}
              {err && <span className="text-tone-error">{err}</span>}
            </span>
          </div>

          <div className="space-y-1">
            <div className="font-medium text-ink">访问方式</div>
            <ul className="list-disc space-y-1 pl-5">
              <li>
                <b>TCP/UDP 隧道</b>：访问 <code className="font-mono">{s.addr}:远程端口</code>
                {s.allow_ports ? `（可用端口 ${s.allow_ports}）` : ''}，例如{' '}
                <code className="font-mono">
                  ssh -p {firstPort} 用户@{s.addr}
                </code>
                。 云服务器的安全组 / 防火墙需放行这些端口。
              </li>
              {caddyRoot ? (
                <li>
                  <b>HTTP 子域名</b>：隧道填子域名 <code className="font-mono">web</code>，即可用 <code className="font-mono">https://web.{caddyRoot}</code>{' '}
                  访问，证书由 Caddy 自动签发；需要 <code className="font-mono">*.{caddyRoot}</code> 解析到 {s.addr}。
                </li>
              ) : root ? (
                <li>
                  <b>HTTP 子域名</b>：隧道填 <code className="font-mono">subdomain = "web"</code>，访问{' '}
                  <code className="font-mono">
                    http://web.{root}
                    {port(vhost, 80)}
                  </code>
                  ；需要 <code className="font-mono">*.{root}</code> 解析到 {s.addr}。
                </li>
              ) : null}
              {vhost > 0 && (
                <li>
                  <b>自己的域名</b>：把域名（如 <code className="font-mono">app.example.com</code>）的 A 记录指向 {s.addr}，隧道里写{' '}
                  <code className="font-mono">customDomains = ["app.example.com"]</code>
                  ，访问 <code className="font-mono">http://app.example.com{port(vhost, 80)}</code>
                  {vhostHttps > 0 && (
                    <>
                      ；https 类型隧道走 <code className="font-mono">https://app.example.com{port(vhostHttps, 443)}</code>
                    </>
                  )}
                  。
                </li>
              )}
              {!root && !vhost && (
                <li>
                  <b>HTTP 域名访问未开启</b>：在服务端菜单「配置」里填写「HTTP 子域名根域」（如 frp.example.com），并把 *.frp.example.com 解析到 {s.addr}。
                </li>
              )}
            </ul>
            {!live?.info && !caddyRoot && (
              <div className="text-[12px] text-muted">未能读取服务端的运行信息（管理 API 未开启或读取失败），HTTP 端口按记录显示，可能不完整。</div>
            )}
          </div>

          <div className="space-y-1">
            <div className="flex items-center justify-between">
              <span className="font-medium text-ink">手动配置示例（frpc.toml）</span>
              <CopyText text={example} />
            </div>
            <pre className="overflow-x-auto rounded-lg bg-surface p-3 font-mono text-[12px] leading-relaxed text-ink">{example}</pre>
            <div className="text-[12px] text-muted">
              保存后运行 <code className="font-mono">frpc -c frpc.toml</code>
              ；Mac 上用 Homebrew 安装的可放到 <code className="font-mono">$(brew --prefix)/etc/frp/frpc.toml</code> 后{' '}
              <code className="font-mono">brew services restart frpc</code>。
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
