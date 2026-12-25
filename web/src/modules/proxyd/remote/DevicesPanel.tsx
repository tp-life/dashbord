import { useEffect, useState } from 'react'
import { Activity, Copy, Laptop, Link2, Loader2, Plus, SquareTerminal, Stethoscope, Trash2 } from 'lucide-react'
import { api } from '../runtime'
import { useShell } from '../runtime'
import { Card, EmptyState, Pill, RowMenu } from '../runtime'
import { BASE } from '../shared'
import type { RemoteCtx } from './RemoteAccessPage'
import { formatTime, maskSecret, parseListen, pathLabel, setEnvSuffix, type ForwardStatus, type Probe } from './types'
import { Dialog, Field } from '@workbench/ui'
import { Snippet, useCopy } from './ui'

export function DevicesPanel({ ctx }: { ctx: RemoteCtx }) {
  const { remotes, act, busy, openTerminal, sshTerm, setSshTerm, st } = ctx
  const { confirm } = useShell()
  const copy = useCopy()
  const [probes, setProbes] = useState<Record<string, Probe>>({})
  const [adding, setAdding] = useState(false)
  const [connect, setConnect] = useState<string | null>(null)
  const sshCmd = (name: string) => `proxyd ssh ${name}${setEnvSuffix(sshTerm)}`

  const probe = async (name: string) => {
    setProbes((p) => ({ ...p, [name]: { ...(p[name] || ({} as Probe)), loading: true } }))
    try {
      const r = await api<Probe>(`${BASE}/remote/ping`, { method: 'POST', body: JSON.stringify({ remote: name }) })
      setProbes((p) => ({ ...p, [name]: r }))
    } catch (e: any) {
      setProbes((p) => ({ ...p, [name]: { online: false, rtt_ms: 0, path: '', checked_at: new Date().toISOString(), error: e.message } }))
    }
  }

  // Probe every saved device once when the list is first shown.
  useEffect(() => {
    remotes.forEach((r) => {
      if (!probes[r.name]) probe(r.name)
    })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [remotes.map((r) => r.name).join()])

  const remove = (name: string) =>
    confirm({
      title: `删除远程设备「${name}」？`,
      description: '只删除本机保存的 token；指向它的端口转发和桌面连接会失效。',
      danger: true,
      confirmLabel: '删除',
      onConfirm: async () => void act('del-' + name, 'DELETE', `/remote/remotes/${encodeURIComponent(name)}`, undefined, '远程设备已删除'),
    })

  return (
    <>
      <Card
        flush
        title="远程设备"
        description="保存对端的 token 后，可以通过隧道 SSH、传文件或建立端口转发。对端需在自己的「本机服务」中开启远程连接。"
        actions={
          <button type="button" onClick={() => setAdding(true)} className="ui-btn ui-btn-primary">
            <Plus className="h-4 w-4" /> 添加设备
          </button>
        }
      >
        {remotes.length === 0 ? (
          <div className="p-5">
            <EmptyState
              icon={Laptop}
              title="还没有远程设备"
              description="在另一台机器的 proxyd「本机服务」里开启远程连接并复制它的 token，然后在这里添加。"
              action={
                <button type="button" onClick={() => setAdding(true)} className="ui-btn">
                  <Plus className="h-4 w-4" /> 添加设备
                </button>
              }
            />
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="ui-table min-w-[760px]">
              <thead>
                <tr>
                  <th>设备</th>
                  <th>连接质量</th>
                  <th>token</th>
                  <th className="w-px text-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {remotes.map((r) => {
                  const p = probes[r.name]
                  return (
                    <tr key={r.name}>
                      <td>
                        <div className="flex items-center gap-3">
                          <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md border border-hairline bg-surface text-muted">
                            <Laptop className="h-4 w-4" strokeWidth={1.8} />
                          </div>
                          <span className="font-medium text-ink">{r.name}</span>
                        </div>
                      </td>
                      <td>
                        {!p || p.loading ? (
                          <span className="inline-flex items-center gap-1.5 text-[12px] text-muted">
                            <Loader2 className="h-3 w-3 animate-spin" /> 检测中
                          </span>
                        ) : p.online ? (
                          <div>
                            <Pill tone={p.path === 'derp' ? 'warn' : 'ok'} dot>
                              {pathLabel(p)} · {p.rtt_ms}ms
                            </Pill>
                            <div className="mt-1 text-[11px] text-muted-soft" title={p.endpoint}>
                              {formatTime(p.checked_at)}
                            </div>
                          </div>
                        ) : (
                          <div>
                            <Pill tone="error" dot>
                              离线
                            </Pill>
                            {p.error && (
                              <div className="mt-1 max-w-[260px] truncate text-[11px] text-tone-error" title={p.error}>
                                {p.error}
                              </div>
                            )}
                          </div>
                        )}
                      </td>
                      <td>
                        <code className="font-mono text-[12px] text-muted">{maskSecret(r.token)}</code>
                      </td>
                      <td>
                        <div className="flex items-center justify-end gap-1">
                          <button type="button" onClick={() => setConnect(r.name)} className="ui-btn h-8">
                            <Link2 className="h-3.5 w-3.5" /> 连接
                          </button>
                          <button
                            type="button"
                            disabled={!st.web_terminal}
                            title={st.web_terminal ? `在浏览器终端执行 ${sshCmd(r.name)}` : '需先在「本机服务」开启 Web 终端'}
                            onClick={() => openTerminal(`SSH · ${r.name}`, sshCmd(r.name))}
                            className="ui-icon-btn disabled:opacity-40"
                            aria-label="在终端中 SSH 连接"
                          >
                            <SquareTerminal className="h-4 w-4" />
                          </button>
                          <RowMenu
                            items={[
                              { label: '重新检测连接', icon: Activity, onClick: () => probe(r.name) },
                              { label: '复制 SSH 命令', icon: Copy, onClick: () => copy(sshCmd(r.name), 'SSH 命令已复制') },
                              { label: '复制诊断命令', icon: Stethoscope, onClick: () => copy(`${sshCmd(r.name)} --diagnose`, '诊断命令已复制') },
                              { label: '删除设备', icon: Trash2, danger: true, separator: true, disabled: busy === 'del-' + r.name, onClick: () => remove(r.name) },
                            ]}
                          />
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
        <label className="flex items-center gap-2 border-t border-hairline-soft px-5 py-3 text-[12px] text-muted">
          <input type="checkbox" checked={sshTerm} onChange={(e) => setSshTerm(e.target.checked)} />
          复制的 SSH 命令和 ssh config 携带 <code className="font-mono text-body">SetEnv TERM=xterm-256color</code>
        </label>
      </Card>

      {adding && <AddDeviceDialog ctx={ctx} onClose={() => setAdding(false)} />}
      {connect && <ConnectDialog ctx={ctx} name={connect} onClose={() => setConnect(null)} />}
    </>
  )
}

function AddDeviceDialog({ ctx, onClose }: { ctx: RemoteCtx; onClose: () => void }) {
  const [name, setName] = useState('')
  const [token, setToken] = useState('')
  const ok = name.trim() && token.trim()
  const save = async () => {
    if (await ctx.act('add-remote', 'POST', '/remote/remotes', { name: name.trim(), token: token.trim() }, `已添加远程设备 ${name.trim()}`)) onClose()
  }
  return (
    <Dialog
      title="添加远程设备"
      description="token 在对端的「本机服务」中获取，或在对端执行 proxyd remote token。"
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn ui-btn-ghost">
            取消
          </button>
          <button type="button" disabled={!ok || ctx.busy === 'add-remote'} onClick={save} className="ui-btn ui-btn-primary">
            {ctx.busy === 'add-remote' && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 添加
          </button>
        </>
      }
    >
      <Field label="名称" hint="在 SSH 命令里使用，例如 proxyd ssh nas">
        <input autoFocus className="ui-input" value={name} onChange={(e) => setName(e.target.value)} placeholder="例如：nas" />
      </Field>
      <Field label="对端 token">
        <textarea className="ui-textarea font-mono text-[12px]" rows={3} value={token} onChange={(e) => setToken(e.target.value)} placeholder="tc…" />
      </Field>
    </Dialog>
  )
}

function ConnectDialog({ ctx, name, onClose }: { ctx: RemoteCtx; name: string; onClose: () => void }) {
  const { st, act, sshTerm } = ctx
  const [user, setUser] = useState('')
  const [token, setToken] = useState<{ loading: boolean; value: string; error: string }>({ loading: true, value: '', error: '' })
  const [creating, setCreating] = useState(false)
  const [created, setCreated] = useState<ForwardStatus | null>(null)

  useEffect(() => {
    let off = false
    api<{ token: string }>(`${BASE}/remote/remotes/${encodeURIComponent(name)}/token`)
      .then((r) => !off && setToken({ loading: false, value: r.token, error: '' }))
      .catch((e) => !off && setToken({ loading: false, value: '', error: e.message }))
    return () => {
      off = true
    }
  }, [name])

  const existing = (st.forwards || []).find((f) => f.remote === name && f.remote_port === 22)
  const fwd = existing?.enabled ? existing : created
  const login = user.trim() ? `${user.trim()}@` : ''
  const { host, port } = parseListen(fwd?.listen || '')
  const sshConfig = [`Host ${name}`, `    ProxyCommand proxyd remote pipe ${token.value} 22`, `    User ${user.trim() || '<登录用户>'}`, ...(sshTerm ? ['    SetEnv TERM=xterm-256color'] : [])].join('\n')

  const createForward = async () => {
    setCreating(true)
    const r = await act<ForwardStatus>('fwd-ssh', 'POST', '/remote/forwards', { name: `ssh-${name}`, listen: '', remote: name, remote_port: 22 }, `SSH 转发 ssh-${name} 已创建`)
    if (r) setCreated(r)
    setCreating(false)
  }
  const enableForward = async () => {
    if (!existing) return
    setCreating(true)
    await act('fwd-on', 'PUT', `/remote/forwards/${encodeURIComponent(existing.name)}`, { enabled: true }, '转发已启用')
    setCreating(false)
  }

  return (
    <Dialog title={`连接到 ${name}`} description="SSH 与文件传输都经过同一条 tailcat 加密隧道，优先 NAT 穿透直连。" onClose={onClose} wide>
      <Field label="登录用户" hint="可选；填写后命令带上 user@ 前缀">
        <input className="ui-input" value={user} onChange={(e) => setUser(e.target.value)} placeholder="例如：root" />
      </Field>

      <section className="space-y-3 rounded-lg border border-hairline p-4">
        <div>
          <div className="text-[13px] font-semibold text-ink">本地转发（推荐）</div>
          <div className="mt-0.5 text-[12px] text-muted">经本机 127.0.0.1 端口连接，任何 SSH / scp 客户端都能用。</div>
        </div>
        {fwd ? (
          <>
            <Snippet label="SSH 登录" text={`ssh ${login}${host} -p ${port}${setEnvSuffix(sshTerm)}`} copyMsg="SSH 命令已复制" />
            <Snippet label="scp 传文件" text={`scp -P ${port} <本地文件> ${login}${host}:<远程路径>`} copyMsg="scp 命令已复制" />
          </>
        ) : existing ? (
          <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted">
            已有转发 {existing.name}，但处于停用状态。
            <button type="button" disabled={creating} onClick={enableForward} className="ui-btn">
              {creating && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 启用 SSH 转发
            </button>
          </div>
        ) : (
          <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted">
            还没有指向该设备 22 端口的转发，创建后会自动分配本机端口。
            <button type="button" disabled={creating} onClick={createForward} className="ui-btn">
              {creating ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />} 创建 SSH 转发
            </button>
          </div>
        )}
      </section>

      <section className="space-y-3 rounded-lg border border-hairline p-4">
        <div>
          <div className="text-[13px] font-semibold text-ink">直接连接（proxyd 命令行）</div>
          <div className="mt-0.5 text-[12px] text-muted">无需创建转发，命令里直接带完整 token，请勿外传。</div>
        </div>
        {token.loading ? (
          <div className="ui-skeleton h-9 rounded-md" />
        ) : token.error ? (
          <div className="text-[12px] text-tone-error">获取 token 失败：{token.error}</div>
        ) : (
          <>
            <Snippet label="SSH" text={`proxyd ssh ${token.value}${setEnvSuffix(sshTerm)}`} copyMsg="命令已复制" />
            <Snippet label="scp" text={`proxyd scp <本地文件> ${token.value}:<远程路径>`} copyMsg="命令已复制" />
            <Snippet label="ssh config（ProxyCommand）" text={sshConfig} multiline copyMsg="ssh config 已复制" />
          </>
        )}
      </section>
    </Dialog>
  )
}
