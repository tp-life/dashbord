import { useRef, useState } from 'react'
import { Copy, Download, KeyRound, Loader2, Plus, RotateCw, Trash2, Unplug, Upload, Users } from 'lucide-react'
import { api, formatBytes } from '../runtime'
import { useShell } from '../runtime'
import { Card, Pill, RowMenu, Tag } from '../runtime'
import { BASE, downloadRaw } from '../shared'
import type { RemoteCtx } from './RemoteAccessPage'
import { allowExpiry, formatTime, maskKey, pathLabel, type AllowEntry, type SSHKey } from './types'
import { Switch } from '@workbench/ui'
import { useCopy } from './ui'

const TTL: Record<string, number> = { '1h': 3_600_000, '1d': 86_400_000, '7d': 604_800_000 }

export function AccessPanel({ ctx }: { ctx: RemoteCtx }) {
  return (
    <div className="space-y-4">
      <ClientsCard ctx={ctx} />
      <div className="grid gap-4 xl:grid-cols-2">
        <AllowCard ctx={ctx} />
        <TempKeyCard ctx={ctx} />
      </div>
      <SSHKeysCard ctx={ctx} />
      <KeyFileCard ctx={ctx} />
    </div>
  )
}

/** Inbound tunnel clients seen by the server (online first). */
function ClientsCard({ ctx }: { ctx: RemoteCtx }) {
  const { st, act, busy } = ctx
  const peers = [...(st.peers || [])].sort((a, b) => Number(b.online) - Number(a.online) || (b.active || 0) - (a.active || 0))
  return (
    <Card flush title="入站客户端" description="完成过握手的隧道客户端，包括未登记到白名单的公钥；列表在隧道重建前不会清空。">
      {peers.length === 0 ? (
        <div className="flex items-center gap-3 px-5 py-8 text-[13px] text-muted">
          <Users className="h-4 w-4" /> 还没有客户端连接过本机。
        </div>
      ) : (
        <div className="overflow-x-auto">
          <table className="ui-table min-w-[820px]">
            <thead>
              <tr>
                <th>客户端</th>
                <th>状态</th>
                <th>路径</th>
                <th className="text-right">收 / 发</th>
                <th className="w-24 text-right">活动连接</th>
                <th className="w-px" />
              </tr>
            </thead>
            <tbody>
              {peers.map((p) => (
                <tr key={p.key}>
                  <td>
                    <div className="font-medium text-ink">{p.name || (p.key === st.temp_key ? '临时身份' : '未登记的客户端')}</div>
                    <code className="font-mono text-[11px] text-muted" title={p.key}>
                      {maskKey(p.key)}
                    </code>
                  </td>
                  <td>
                    <Pill tone={p.online ? 'ok' : 'neutral'} dot>
                      {p.online ? '在线' : '离线'}
                    </Pill>
                    {p.last_handshake && <div className="mt-1 text-[11px] text-muted-soft">握手 {formatTime(p.last_handshake)}</div>}
                  </td>
                  <td className="text-[12px] text-body">
                    {pathLabel(p)}
                    {p.rtt_ms ? <span className="text-muted"> · {p.rtt_ms}ms</span> : null}
                    {p.endpoint && <div className="font-mono text-[11px] text-muted-soft">{p.endpoint}</div>}
                  </td>
                  <td className="whitespace-nowrap text-right font-mono text-[12px] text-muted">
                    {formatBytes(p.rx_bytes)} / {formatBytes(p.tx_bytes)}
                  </td>
                  <td className="text-right font-mono tabular-nums text-ink">{p.active || 0}</td>
                  <td>
                    <button
                      type="button"
                      disabled={!p.active || busy === 'dc-' + p.key}
                      onClick={() => act('dc-' + p.key, 'POST', '/remote/clients/disconnect', { key: p.key }, '已断开该客户端')}
                      className="ui-btn h-7 whitespace-nowrap px-2.5 text-[12px]"
                    >
                      <Unplug className="h-3 w-3" /> 断开
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  )
}

function AllowCard({ ctx }: { ctx: RemoteCtx }) {
  const { st, act, busy } = ctx
  const { confirm } = useShell()
  const allow = st.allow || []
  const activity = st.client_activity || {}
  const [f, setF] = useState({ key: '', name: '', ttl: 'permanent', ports: '' })
  const ports = f.ports.trim() ? f.ports.split(/[,，\s]+/).filter(Boolean).map(Number) : []
  const portsOk = ports.every((p) => Number.isInteger(p) && p > 0 && p < 65536)
  const ok = f.key.trim().startsWith('nodekey:') && !allow.some((a) => a.key === f.key.trim()) && portsOk

  const save = (next: AllowEntry[], msg: string) => act('allow', 'POST', '/remote/allow', { entries: next }, msg)
  const add = async () => {
    const entry: AllowEntry = {
      key: f.key.trim(),
      ...(f.name.trim() ? { name: f.name.trim() } : {}),
      ...(TTL[f.ttl] ? { expires_at: new Date(Date.now() + TTL[f.ttl]).toISOString() } : {}),
      ...(ports.length ? { ports } : {}),
    }
    if (await save([...allow, entry], '已加入白名单')) setF({ key: '', name: '', ttl: 'permanent', ports: '' })
  }
  const remove = (e: AllowEntry) =>
    confirm({
      title: `从白名单移除「${e.name || maskKey(e.key)}」？`,
      description: allow.length === 1 ? '这是最后一条。白名单清空后，所有持有 token 的客户端都可以连接。' : '该客户端之后将无法再连接本机。',
      danger: true,
      confirmLabel: '移除',
      onConfirm: async () => void save(allow.filter((x) => x.key !== e.key), '已移出白名单'),
    })

  return (
    <Card title="客户端白名单" description={allow.length ? '只有名单内的隧道身份可以访问本机端口。' : '白名单为空：任何持有 token 的客户端都可以连接。'}>
      {allow.length > 0 && (
        <ul className="-mx-5 -mt-5 mb-4 divide-y divide-hairline-soft border-b border-hairline-soft">
          {allow.map((e) => {
            const exp = allowExpiry(e)
            return (
              <li key={e.key} className="flex items-center justify-between gap-3 px-5 py-3">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="text-[13px] font-medium text-ink">{e.name || '未命名'}</span>
                    <Pill tone={exp.expired ? 'error' : e.expires_at ? 'warn' : 'neutral'}>{exp.label}</Pill>
                    {e.ports?.length ? <Tag mono>端口 {e.ports.join(',')}</Tag> : null}
                    {activity[e.key] ? <Pill tone="ok">{activity[e.key]} 个连接</Pill> : null}
                  </div>
                  <code className="mt-0.5 block truncate font-mono text-[11px] text-muted" title={e.key}>
                    {e.key}
                  </code>
                </div>
                <button type="button" aria-label="移出白名单" onClick={() => remove(e)} className="ui-icon-btn shrink-0 hover:!text-tone-error">
                  <Trash2 className="h-4 w-4" />
                </button>
              </li>
            )
          })}
        </ul>
      )}
      <form
        className="space-y-2"
        onSubmit={(e) => {
          e.preventDefault()
          if (ok) add()
        }}
      >
        <input className="ui-input h-9 font-mono text-[12px]" value={f.key} onChange={(e) => setF({ ...f, key: e.target.value })} placeholder="nodekey:…（对端「本机服务」里的客户端公钥）" />
        <div className="flex flex-wrap gap-2">
          <input className="ui-input h-9 w-32" value={f.name} onChange={(e) => setF({ ...f, name: e.target.value })} placeholder="别名（可选）" />
          <select className="ui-select h-9 w-28" value={f.ttl} onChange={(e) => setF({ ...f, ttl: e.target.value })}>
            <option value="permanent">永久</option>
            <option value="1h">1 小时</option>
            <option value="1d">1 天</option>
            <option value="7d">7 天</option>
          </select>
          <input className={`ui-input h-9 w-32 font-mono ${portsOk ? '' : 'border-tone-error'}`} value={f.ports} onChange={(e) => setF({ ...f, ports: e.target.value })} placeholder="端口，如 22,80" />
          <button type="submit" disabled={!ok || busy === 'allow'} className="ui-btn h-9">
            <Plus className="h-3.5 w-3.5" /> 添加
          </button>
        </div>
      </form>
    </Card>
  )
}

function TempKeyCard({ ctx }: { ctx: RemoteCtx }) {
  const { st, act, busy } = ctx
  const { notify } = useShell()
  const copy = useCopy()
  const peer = (st.peers || []).find((p) => p.key === st.temp_key)
  const copyPair = async (which: 'public' | 'private') => {
    try {
      const r = await api<{ public: string; private: string }>(`${BASE}/remote/tempkey`)
      await copy(r[which], which === 'public' ? '临时身份公钥已复制' : '临时身份私钥已复制，请只交给要连接的客户端')
    } catch (e: any) {
      notify(e.message, true)
    }
  }
  return (
    <Card
      title="临时身份"
      description="应急用的客户端身份：把私钥交给对方，对方即可以白名单身份连接；随时可以重置作废。"
      actions={
        <button type="button" disabled={busy === 'temp'} onClick={() => act('temp', 'POST', '/remote/tempkey/reset', {}, st.temp_key ? '临时身份已重置，旧私钥立即失效' : '临时身份已生成')} className="ui-btn">
          {busy === 'temp' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RotateCw className="h-3.5 w-3.5" />} {st.temp_key ? '重置' : '生成'}
        </button>
      }
    >
      {st.temp_key ? (
        <div className="space-y-3">
          <div className="flex flex-wrap items-center gap-2">
            <code className="min-w-0 flex-1 truncate font-mono text-[12px] text-ink" title={st.temp_key}>
              {st.temp_key}
            </code>
            {peer && (
              <Pill tone={peer.online ? 'ok' : 'neutral'} dot>
                {peer.online ? '使用中' : '曾连接'}
              </Pill>
            )}
          </div>
          <div className="flex gap-2">
            <button type="button" onClick={() => copyPair('public')} className="ui-btn">
              <Copy className="h-3.5 w-3.5" /> 复制公钥
            </button>
            <button type="button" onClick={() => copyPair('private')} className="ui-btn">
              <KeyRound className="h-3.5 w-3.5" /> 复制私钥
            </button>
          </div>
        </div>
      ) : (
        <div className="text-[13px] text-muted">尚未生成。</div>
      )}
    </Card>
  )
}

function SSHKeysCard({ ctx }: { ctx: RemoteCtx }) {
  const { st, act, busy } = ctx
  const { confirm } = useShell()
  const copy = useCopy()
  const keys = st.ssh_keys || []
  const [name, setName] = useState('')
  const [text, setText] = useState('')
  const [expiry, setExpiry] = useState<{ fp: string; value: string } | null>(null)

  const run = (key: string, method: string, path: string, body: any, msg: string) => act(key, method, path, body, msg)
  const remove = (k: SSHKey) =>
    confirm({
      title: `删除 SSH 公钥「${k.name || k.fingerprint}」？`,
      description: '使用这把公钥的客户端将无法再登录内嵌 SSH。',
      danger: true,
      confirmLabel: '删除',
      onConfirm: async () => void run('kdel', 'DELETE', '/remote/ssh-keys', { identifier: k.fingerprint }, 'SSH 公钥已删除'),
    })

  return (
    <Card
      flush
      title="SSH 登录公钥"
      description="在隧道身份之外，再要求客户端持有这些公钥之一才能登录内嵌 SSH。私钥始终留在客户端。"
      actions={
        <label className="flex items-center gap-2 text-[13px] text-body">
          额外要求公钥认证
          <Switch label="额外要求 SSH 公钥认证" checked={st.ssh_auth_required} busy={busy === 'kauth'} onChange={(v) => run('kauth', 'POST', '/remote/ssh-auth', { required: v }, v ? '已开启 SSH 公钥认证' : '已恢复隧道免密登录')} />
        </label>
      }
    >
      {st.ssh_auth_required && keys.length === 0 && (
        <div className="border-b border-hairline-soft bg-tone-error-soft px-5 py-2.5 text-[12px] text-tone-error">还没有授权公钥，当前会拒绝所有内嵌 SSH 登录。</div>
      )}
      {keys.length > 0 && (
        <div className="overflow-x-auto">
          <table className="ui-table min-w-[760px]">
            <thead>
              <tr>
                <th>公钥</th>
                <th>状态</th>
                <th>到期</th>
                <th>最近认证</th>
                <th className="w-20 text-right">连接</th>
                <th className="w-px" />
              </tr>
            </thead>
            <tbody>
              {keys.map((k) => {
                const exp = allowExpiry(k)
                return (
                  <tr key={k.fingerprint}>
                    <td>
                      <div className="font-medium text-ink">{k.name || '未命名公钥'}</div>
                      <code className="font-mono text-[11px] text-muted">
                        {k.type} · {k.fingerprint}
                      </code>
                    </td>
                    <td>
                      <Pill tone={k.disabled || k.expired ? 'error' : 'ok'} dot>
                        {k.disabled ? '已禁用' : k.expired ? '已过期' : '已启用'}
                      </Pill>
                    </td>
                    <td className="text-[12px] text-body">
                      {expiry?.fp === k.fingerprint ? (
                        <form
                          className="flex items-center gap-1"
                          onSubmit={async (e) => {
                            e.preventDefault()
                            if (await run('kexp', 'PATCH', '/remote/ssh-keys', { identifier: k.fingerprint, expires_at: expiry.value ? new Date(expiry.value).toISOString() : '' }, '到期时间已更新')) setExpiry(null)
                          }}
                        >
                          <input type="datetime-local" className="ui-input-sm w-44" value={expiry.value} onChange={(e) => setExpiry({ ...expiry, value: e.target.value })} />
                          <button type="submit" className="ui-btn h-7 px-2 text-[12px]">
                            {expiry.value ? '保存' : '设为永久'}
                          </button>
                        </form>
                      ) : (
                        exp.label
                      )}
                    </td>
                    <td className="whitespace-nowrap text-[12px] text-muted">{k.last_used_at ? formatTime(k.last_used_at) : '本次运行暂无'}</td>
                    <td className="text-right font-mono tabular-nums text-ink">{k.active || 0}</td>
                    <td>
                      <RowMenu
                        items={[
                          { label: '复制公钥', icon: Copy, onClick: () => copy(k.public_key, 'SSH 公钥已复制') },
                          { label: '设置到期时间', icon: KeyRound, onClick: () => setExpiry({ fp: k.fingerprint, value: '' }) },
                          { label: k.disabled ? '启用' : '禁用', icon: KeyRound, onClick: () => run('ktog', 'PATCH', '/remote/ssh-keys', { identifier: k.fingerprint, disabled: !k.disabled }, k.disabled ? '公钥已启用' : '公钥已禁用') },
                          { label: '断开现有连接', icon: Unplug, disabled: !k.active, onClick: () => run('kdc', 'POST', '/remote/ssh-keys/disconnect', { fingerprint: k.fingerprint }, '已断开该公钥的现有连接') },
                          { label: '删除', icon: Trash2, danger: true, separator: true, onClick: () => remove(k) },
                        ]}
                      />
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      <form
        className="space-y-2 border-t border-hairline-soft p-5"
        onSubmit={async (e) => {
          e.preventDefault()
          if (await run('kadd', 'POST', '/remote/ssh-keys', { name: name.trim(), public_key: text }, 'SSH 公钥已添加')) {
            setName('')
            setText('')
          }
        }}
      >
        <div className="text-[13px] font-medium text-ink">添加公钥</div>
        <input className="ui-input h-9 max-w-xs" value={name} maxLength={128} onChange={(e) => setName(e.target.value)} placeholder="名称（可选），如 工作电脑" />
        <textarea className="ui-textarea font-mono text-[12px]" rows={3} value={text} onChange={(e) => setText(e.target.value)} placeholder="ssh-ed25519 AAAA…（也可以粘贴多行 authorized_keys）" />
        <div className="flex items-center gap-2">
          <label className="ui-btn cursor-pointer">
            <Upload className="h-3.5 w-3.5" /> 读取 .pub 文件
            <input
              type="file"
              className="hidden"
              onChange={async (e) => {
                const f = e.target.files?.[0]
                if (f && f.size <= 64 * 1024) setText(await f.text())
                e.target.value = ''
              }}
            />
          </label>
          <button type="submit" disabled={!text.trim() || busy === 'kadd'} className="ui-btn ui-btn-primary">
            <Plus className="h-3.5 w-3.5" /> 添加公钥
          </button>
        </div>
      </form>
    </Card>
  )
}

function KeyFileCard({ ctx }: { ctx: RemoteCtx }) {
  const { st, act, busy, reload } = ctx
  const { notify, confirm } = useShell()
  const [path, setPath] = useState('')
  const [importing, setImporting] = useState(false)
  const input = useRef<HTMLInputElement | null>(null)

  const importKey = (file: File) =>
    confirm({
      title: '导入服务端私钥？',
      description: '本机隧道身份会切换为导入的密钥，token 随之改变，已分享出去的旧 token 将失效。',
      danger: true,
      confirmLabel: '导入并切换',
      onConfirm: async () => {
        setImporting(true)
        try {
          const res = await fetch(`${BASE}/remote/keyfile/import`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: await file.text() })
          if (!res.ok) throw new Error((await res.json().catch(() => ({}))).error || `HTTP ${res.status}`)
          notify('服务端身份已切换')
          await reload()
        } catch (e: any) {
          notify(`导入失败：${e.message}`, true)
        } finally {
          setImporting(false)
        }
      },
    })

  return (
    <Card title="服务端身份文件" description="保存或迁移本机的隧道身份。私钥决定本机 token，请妥善保管导出的文件。">
      <div className="space-y-4">
        <div className="flex flex-wrap items-center gap-2 text-[12px] text-muted">
          当前使用
          <code className="font-mono text-ink">{st.key_file || '—'}</code>
          <Tag>{st.custom_key_file ? '自定义路径' : '内置托管'}</Tag>
        </div>
        <form
          className="flex flex-wrap gap-2"
          onSubmit={async (e) => {
            e.preventDefault()
            if (await act('kf', 'POST', '/remote/keyfile', { path: path.trim() }, '密钥文件路径已保存')) setPath('')
          }}
        >
          <input className="ui-input h-9 min-w-[260px] flex-1 font-mono" value={path} onChange={(e) => setPath(e.target.value)} placeholder="自定义 tailcat 密钥文件路径（可用 ~/ 开头）" />
          <button type="submit" disabled={!path.trim() || busy === 'kf'} className="ui-btn h-9">
            保存路径
          </button>
          {st.custom_key_file && (
            <button type="button" onClick={() => act('kf', 'POST', '/remote/keyfile', { path: '' }, '已恢复内置托管密钥')} className="ui-btn ui-btn-ghost h-9">
              恢复内置托管
            </button>
          )}
        </form>
        <div className="flex flex-wrap gap-2 border-t border-hairline-soft pt-4">
          <button
            type="button"
            onClick={() => downloadRaw('/remote/keyfile/export', 'proxyd-server.private.json').catch((e) => notify(e.message, true))}
            className="ui-btn"
          >
            <Download className="h-3.5 w-3.5" /> 导出私钥
          </button>
          <button type="button" disabled={importing} onClick={() => input.current?.click()} className="ui-btn">
            {importing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Upload className="h-3.5 w-3.5" />} 导入私钥
          </button>
          <input
            ref={input}
            type="file"
            accept=".json,application/json"
            className="hidden"
            onChange={(e) => {
              const f = e.target.files?.[0]
              if (f) importKey(f)
              e.target.value = ''
            }}
          />
        </div>
      </div>
    </Card>
  )
}
