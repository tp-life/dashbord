import { useEffect, useState } from 'react'
import { Copy, Loader2, Plus, X } from 'lucide-react'
import { api } from '../runtime'
import { useShell } from '../runtime'
import { Card, Pill } from '../runtime'
import { BASE } from '../shared'
import type { RemoteCtx } from './RemoteAccessPage'
import { SettingRow, Switch } from '@workbench/ui'
import { useCopy } from './ui'

export function ServicePanel({ ctx }: { ctx: RemoteCtx }) {
  const { st, act, busy } = ctx
  const { confirm } = useShell()
  const copy = useCopy()
  const serve = st.serve || []
  const targets = st.serve_targets || []
  const [port, setPort] = useState('')
  const [tPort, setTPort] = useState('')
  const [tAddr, setTAddr] = useState('')
  const [shellUser, setShellUser] = useState('')
  const [relay, setRelay] = useState<{ region: string; derpmap_url: string } | null>(null)

  useEffect(() => {
    api<{ region: string; derpmap_url: string }>(`${BASE}/remote/relay`)
      .then(setRelay)
      .catch(() => setRelay({ region: '', derpmap_url: '' }))
  }, [])

  const setWebTerminal = (on: boolean) => {
    if (on && !st.api_loopback) {
      confirm({
        title: '在非本机可访问的接口上开启 Web 终端？',
        description: `proxyd 管理接口监听在 ${st.api_listen}，能访问它的人在通过认证后就能获得本机 shell（用户 ${st.session_user}）。`,
        danger: true,
        confirmLabel: '仍然开启',
        onConfirm: async () => void act('wt', 'POST', '/remote/web-terminal', { enabled: true, acknowledge_exposure: true }, 'Web 终端已开启'),
      })
      return
    }
    act('wt', 'POST', '/remote/web-terminal', { enabled: on, acknowledge_exposure: false }, on ? 'Web 终端已开启' : 'Web 终端已关闭')
  }

  const { notify } = useShell()
  const copyToken = async () => {
    try {
      const r = await api<{ token: string }>(`${BASE}/remote/token`)
      if (!r.token) throw new Error('服务未运行，暂时没有 token')
      await copy(r.token, '完整 token 已复制，请只发给信任的设备')
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const addPort = async (p: number) => {
    if (!Number.isInteger(p) || p < 1 || p > 65535 || serve.includes(p)) return
    if (await act('serve', 'POST', '/remote/serve', { ports: [...serve, p].sort((a, b) => a - b) }, `已开放端口 ${p}`)) setPort('')
  }

  return (
    <div className="grid gap-4 xl:grid-cols-2">
      <Card title="隧道服务" description="让其他设备经 tailcat 隧道访问本机。">
        <div className="-my-3.5 divide-y divide-hairline-soft">
          <SettingRow
            title="远程连接服务"
            description={st.running ? '运行中' : st.error ? <span className="text-tone-error">{st.error}</span> : '开启后同时开启内嵌 SSH'}
          >
            <Switch label="远程连接服务" checked={st.enabled} busy={busy === 'srv'} onChange={(v) => act('srv', 'POST', '/remote', { enabled: v }, v ? '远程连接服务已开启' : '远程连接服务已关闭')} />
          </SettingRow>
          <SettingRow title="内嵌 SSH 服务" description="隧道 22 端口由 proxyd 进程内的 SSH 处理，支持本地回环端口转发。">
            <Switch label="内嵌 SSH 服务" checked={st.builtin_ssh} busy={busy === 'bssh'} onChange={(v) => act('bssh', 'POST', '/remote/builtin-ssh', { enabled: v }, v ? '内嵌 SSH 已开启' : '内嵌 SSH 已关闭')} />
          </SettingRow>
          <SettingRow title="后量子混合握手" description="实验性，ML-KEM-768。需要 tailcat / proxyd v0.8.0 以上的客户端，切换会更新本机 token。">
            <Switch label="后量子混合握手" checked={st.hybrid} busy={busy === 'hyb'} onChange={(v) => act('hyb', 'POST', '/remote/hybrid', { enabled: v }, v ? '已开启混合握手' : '已关闭混合握手')} />
          </SettingRow>
          <SettingRow
            title="Web 终端"
            description={
              <>
                在浏览器中打开本机 shell（用户 {st.session_user || '—'}）。
                {!st.api_loopback && <span className="text-tone-warn"> 管理接口当前允许非本机访问。</span>}
              </>
            }
          >
            <Switch label="Web 终端" checked={st.web_terminal} busy={busy === 'wt'} onChange={setWebTerminal} />
          </SettingRow>
        </div>
      </Card>

      <Card title="本机身份" description="对端用 token 连接本机；客户端公钥用于对端的白名单。">
        <div className="space-y-4">
          <div>
            <div className="ui-label">本机 token</div>
            <div className="flex items-center gap-2">
              <code className="flex h-9 min-w-0 flex-1 items-center truncate rounded-md border border-hairline bg-surface px-3 font-mono text-[12px] text-ink">
                {st.token || <span className="font-sans text-muted">服务运行后生成</span>}
              </code>
              <button type="button" disabled={!st.token} onClick={copyToken} className="ui-btn h-9">
                <Copy className="h-3.5 w-3.5" /> 复制完整 token
              </button>
            </div>
          </div>
          <div>
            <div className="ui-label">客户端公钥</div>
            <div className="flex items-center gap-2">
              <code className="flex h-9 min-w-0 flex-1 items-center truncate rounded-md border border-hairline bg-surface px-3 font-mono text-[12px] text-ink">{st.client_key || '—'}</code>
              <button type="button" disabled={!st.client_key} onClick={() => copy(st.client_key || '', '客户端公钥已复制')} className="ui-btn h-9">
                <Copy className="h-3.5 w-3.5" /> 复制
              </button>
            </div>
          </div>
          <form
            className="pt-1"
            onSubmit={async (e) => {
              e.preventDefault()
              if (await act('su', 'POST', '/remote/shell-user', { shell_user: shellUser.trim() }, '远程会话用户已更新')) setShellUser('')
            }}
          >
            <div className="ui-label">远程会话用户</div>
            <div className="flex items-center gap-2">
              <input className="ui-input h-9" value={shellUser} onChange={(e) => setShellUser(e.target.value)} placeholder={st.shell_user ? `当前：${st.shell_user}` : `当前使用进程用户 ${st.session_user}`} />
              <button type="submit" disabled={!shellUser.trim() || busy === 'su'} className="ui-btn h-9">
                保存
              </button>
              {st.shell_user && (
                <button type="button" onClick={() => act('su', 'POST', '/remote/shell-user', { shell_user: '' }, '已恢复为进程用户')} className="ui-btn ui-btn-ghost h-9">
                  恢复进程用户
                </button>
              )}
            </div>
            <div className="mt-1.5 text-[12px] text-muted">内嵌 SSH 与 Web 终端以此用户运行；proxyd 以 root 运行时必须设置一个普通用户。</div>
          </form>
        </div>
      </Card>

      <Card
        title="暴露端口"
        description="持有 token 的对端可以经隧道访问这些本机端口。"
        actions={
          !serve.includes(22) && (
            <button type="button" disabled={busy === 'serve'} onClick={() => addPort(22)} className="ui-btn">
              开放 SSH（22）
            </button>
          )
        }
      >
        <div className="flex flex-wrap gap-2">
          {serve.length === 0 && <span className="text-[13px] text-muted">尚未暴露任何端口。</span>}
          {serve.map((p) => (
            <span key={p} className="inline-flex h-7 items-center gap-1 rounded-md border border-hairline bg-surface pl-2.5 pr-1 font-mono text-[12px] text-ink">
              {p}
              {p === 22 && <span className="font-sans text-[11px] text-muted">SSH</span>}
              <button
                type="button"
                aria-label={`取消暴露端口 ${p}`}
                onClick={() => act('serve', 'POST', '/remote/serve', { ports: serve.filter((x) => x !== p) }, `已取消暴露 ${p}`)}
                className="ui-icon-btn h-5 w-5"
              >
                <X className="h-3 w-3" />
              </button>
            </span>
          ))}
        </div>
        <form
          className="mt-4 flex gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            addPort(Number.parseInt(port, 10))
          }}
        >
          <input className="ui-input h-9 w-40 font-mono" inputMode="numeric" value={port} onChange={(e) => setPort(e.target.value)} placeholder="端口，如 8080" />
          <button type="submit" disabled={!port || busy === 'serve'} className="ui-btn h-9">
            <Plus className="h-3.5 w-3.5" /> 添加端口
          </button>
        </form>

        <div className="mt-6 border-t border-hairline-soft pt-4">
          <div className="text-[13px] font-medium text-ink">自定义映射</div>
          <div className="mt-0.5 text-[12px] text-muted">把隧道端口映射到本机其他端口、局域网主机或 Unix Socket。</div>
          {targets.length > 0 && (
            <ul className="mt-3 divide-y divide-hairline-soft rounded-md border border-hairline">
              {targets.map((t) => (
                <li key={t.port} className="flex items-center justify-between gap-3 px-3 py-2 font-mono text-[12px]">
                  <span>
                    <span className="text-ink">{t.port}</span> <span className="text-muted-soft">→</span> <span className="text-body">{t.target}</span>
                  </span>
                  <button
                    type="button"
                    aria-label={`删除映射 ${t.port}`}
                    onClick={() => act('st', 'POST', '/remote/serve-targets', { targets: targets.filter((x) => x.port !== t.port) }, '映射已删除')}
                    className="ui-icon-btn h-6 w-6"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </li>
              ))}
            </ul>
          )}
          <form
            className="mt-3 flex flex-wrap gap-2"
            onSubmit={async (e) => {
              e.preventDefault()
              const p = Number.parseInt(tPort, 10)
              if (!Number.isInteger(p) || p < 1 || p > 65535 || !tAddr.trim()) return
              const next = [...targets.filter((x) => x.port !== p), { port: p, target: tAddr.trim() }].sort((a, b) => a.port - b.port)
              if (await act('st', 'POST', '/remote/serve-targets', { targets: next }, '映射已保存')) {
                setTPort('')
                setTAddr('')
              }
            }}
          >
            <input className="ui-input h-9 w-28 font-mono" inputMode="numeric" value={tPort} onChange={(e) => setTPort(e.target.value)} placeholder="隧道端口" />
            <input className="ui-input h-9 min-w-[200px] flex-1 font-mono" value={tAddr} onChange={(e) => setTAddr(e.target.value)} placeholder="80 / 10.0.0.2:5555 / /run/app.sock" />
            <button type="submit" disabled={!tPort || !tAddr.trim() || busy === 'st'} className="ui-btn h-9">
              <Plus className="h-3.5 w-3.5" /> 添加映射
            </button>
          </form>
        </div>
      </Card>

      <Card title="DERP 中继" description="tailcat 的引导与兜底中继；留空使用默认公共网络。">
        {!relay ? (
          <div className="ui-skeleton h-24 rounded-md" />
        ) : (
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault()
              act('relay', 'POST', '/remote/relay', { region: relay.region.trim(), derpmap_url: relay.derpmap_url.trim() }, '中继配置已保存')
            }}
          >
            <label className="block">
              <span className="ui-label">区域或自建主机</span>
              <input className="ui-input font-mono" value={relay.region} onChange={(e) => setRelay({ ...relay, region: e.target.value })} placeholder="留空自动；区域 ID 如 302；或 derp.example.com" />
            </label>
            <label className="block">
              <span className="ui-label">DERP map URL</span>
              <input className="ui-input font-mono" value={relay.derpmap_url} onChange={(e) => setRelay({ ...relay, derpmap_url: e.target.value })} placeholder="https://control.example.com/derpmap/default" />
              <span className="mt-1.5 block text-[12px] text-muted">可选；私有地图可以使用带鉴权参数的地址。</span>
            </label>
            <div className="flex items-center gap-2">
              <button type="submit" disabled={busy === 'relay'} className="ui-btn ui-btn-primary">
                {busy === 'relay' && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 保存中继配置
              </button>
              <button
                type="button"
                disabled={busy === 'relay'}
                onClick={async () => {
                  if (await act('relay', 'POST', '/remote/relay', { region: '', derpmap_url: '' }, '已恢复默认中继')) setRelay({ region: '', derpmap_url: '' })
                }}
                className="ui-btn ui-btn-ghost"
              >
                恢复默认
              </button>
              {st.region && <Pill tone="info">当前 {st.region}</Pill>}
            </div>
          </form>
        )}
      </Card>
    </div>
  )
}
