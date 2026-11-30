import { useMemo, useState } from 'react'
import { Copy, ExternalLink, Gauge, Link2, Network, Plus, Search, Shield, Trash2, Unplug } from 'lucide-react'
import { useShell } from '../../shell/context'
import { Btn, Card, Check, Delay, srcLabel, Empty, Field, Modal, ModalActions, OutlineBtn, PageTitle, Segmented, useProxydGet, type ActFn, type ManualNode, type NodeEntry, type Overview } from './shared'

type Sort = 'default' | 'delay' | 'name'

interface Enrollment {
  name: string
  auth_mode: string
  state: string
  registration_url?: string
  message?: string
  updated_at?: string
}

const ENROLL_STATE: Record<string, { label: string; cls: string }> = {
  connected: { label: '已加入 Tailnet', cls: 'text-emerald-300' },
  waiting_approval: { label: '等待管理员批准', cls: 'text-amber-300' },
  error: { label: '注册失败', cls: 'text-rose-300' },
}

export function NodesPage({ ov, act, busy, active }: { ov: Overview; act: ActFn; busy: string; active: boolean }) {
  const { confirm, notify } = useShell()
  const [q, setQ] = useState('')
  const [source, setSource] = useState('')
  const [onlyAlive, setOnlyAlive] = useState(false)
  const [sort, setSort] = useState<Sort>('default')
  const [link, setLink] = useState({ name: '', url: '' })
  const [vpn, setVpn] = useState<'tailscale' | 'openvpn' | 'json' | null>(null)
  const hasTailscale = ov.manual_nodes.some((n) => n.type === 'tailscale')
  const { data: enrollments } = useProxydGet<Enrollment[] | null>('/tailscale/enrollments', active && hasTailscale, 4000)

  const sources = useMemo(() => Array.from(new Set(ov.nodes.map((n) => n.subscription || ''))), [ov.nodes])
  const nodes = useMemo(() => {
    let list = ov.nodes.filter((n) => (!q || n.name.toLowerCase().includes(q.toLowerCase())) && (!source || (n.subscription || '') === (source === '__manual' ? '' : source)) && (!onlyAlive || n.alive))
    if (sort === 'delay') list = [...list].sort((a, b) => (a.alive === b.alive ? a.delay - b.delay : a.alive ? -1 : 1))
    if (sort === 'name') list = [...list].sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'))
    return list
  }, [ov.nodes, q, source, onlyAlive, sort])

  const addLink = async () => {
    if (await act('node-add', 'POST', '/manual-nodes', { url: link.url.trim(), name: link.name.trim() || undefined }, '手动节点已添加')) setLink({ name: '', url: '' })
  }

  const removeManual = (n: ManualNode) => {
    const setup = n.type === 'tailscale' || n.type === 'openvpn'
    confirm({
      title: setup ? `终止 ${n.type === 'tailscale' ? 'Tailscale' : 'OpenVPN'} 接入` : '删除手动节点',
      description: setup ? `将删除节点「${n.name}」，并清理引用它的策略组与受管路由规则。` : `确定删除「${n.name || n.url}」？`,
      confirmLabel: setup ? '终止并删除' : '删除',
      danger: true,
      onConfirm: () => {
        if (setup) act('node-d-' + n.index, 'DELETE', `/${n.type}/setups/${encodeURIComponent(n.name)}`, undefined, `${n.name} 已终止接入`)
        else act('node-d-' + n.index, 'DELETE', `/manual-nodes/${n.index}`, undefined, '手动节点已删除')
      },
    })
  }

  return (
    <div className="space-y-5">
      <PageTitle title="代理节点" sub={`${ov.nodes.filter((n) => n.alive).length} / ${ov.nodes.length} 可用`}>
        <OutlineBtn busy={busy === 'test' || ov.testing} icon={Gauge} onClick={() => act('test', 'POST', '/test', {}, '已开始测速')}>
          {ov.testing ? '测速中…' : '全部测速'}
        </OutlineBtn>
      </PageTitle>

      <div className="flex flex-wrap items-center gap-2 text-xs">
        <div className="relative">
          <Search className="pointer-events-none absolute left-2 top-2 h-3.5 w-3.5 text-slate-500" />
          <input className="ui-input-sm w-56 pl-7" value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索节点名称" />
        </div>
        <select className="ui-select-sm" value={source} onChange={(e) => setSource(e.target.value)}>
          <option value="">全部来源</option>
          {sources.map((s) => (
            <option key={s || '__manual'} value={s || '__manual'}>
              {srcLabel(s)}
            </option>
          ))}
        </select>
        <Check checked={onlyAlive} onChange={setOnlyAlive}>
          仅可用
        </Check>
        <div className="ml-auto">
          <Segmented
            value={sort}
            busy={false}
            onChange={(v) => setSort(v as Sort)}
            options={[
              { id: 'default', label: '默认' },
              { id: 'delay', label: '按延迟' },
              { id: 'name', label: '按名称' },
            ]}
          />
        </div>
      </div>

      <div className="ui-card overflow-x-auto">
        <table className="w-full text-xs">
          <thead className="bg-slate-950/60 text-[12px] text-slate-500">
            <tr>
              <th className="px-4 py-2 text-left font-medium">节点</th>
              <th className="px-4 py-2 text-left font-medium">协议</th>
              <th className="px-4 py-2 text-left font-medium">来源</th>
              <th className="px-4 py-2 text-right font-medium">端口</th>
              <th className="px-4 py-2 text-right font-medium">延迟</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-800">
            {nodes.map((n: NodeEntry) => (
              <tr key={n.key || n.name} className="hover:bg-slate-800/30">
                <td className="max-w-xs px-4 py-2 text-slate-200">
                  <div className="truncate" title={n.name}>
                    {n.name}
                  </div>
                  {!n.alive && n.fail_reason && <div className="truncate text-[11px] text-rose-300/70">{n.fail_reason}</div>}
                </td>
                <td className="px-4 py-2 font-mono text-[12px] text-slate-400">
                  {n.type}
                  {n.tunnel && <span className="ml-1 rounded bg-violet-500/15 px-1 text-[11px] text-violet-300">隧道</span>}
                </td>
                <td className="px-4 py-2 text-slate-500">{srcLabel(n.subscription)}</td>
                <td className="px-4 py-2 text-right font-mono text-[12px] text-slate-400">{n.port || '—'}</td>
                <td className="px-4 py-2 text-right">
                  <Delay n={n} />
                </td>
              </tr>
            ))}
            {nodes.length === 0 && (
              <tr>
                <td colSpan={5}>
                  <Empty>{ov.nodes.length ? '没有匹配的节点' : '暂无节点：在「订阅」中添加订阅，或在下方添加手动节点'}</Empty>
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      <Card
        title="手动节点"
        icon={Link2}
        sub="分享链接、HTTP/SOCKS5 代理或 VPN 隧道；「远程部署」中一键自建的节点会自动加入"
        actions={
          <>
            <Btn icon={Network} onClick={() => setVpn('tailscale')}>
              Tailscale 接入
            </Btn>
            <Btn icon={Shield} onClick={() => setVpn('openvpn')}>
              OpenVPN 接入
            </Btn>
            <Btn icon={Plus} onClick={() => setVpn('json')}>
              其他隧道
            </Btn>
          </>
        }
      >
        <div className="divide-y divide-slate-800">
          {ov.manual_nodes.map((n) => {
            const en = enrollments?.find((e) => e.name === n.name)
            const est = en ? ENROLL_STATE[en.state] || { label: '正在发起注册', cls: 'text-sky-300' } : null
            return (
              <div key={n.index} className="px-4 py-2.5">
                <div className="flex items-center justify-between gap-3">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2 truncate text-xs font-medium text-slate-200">
                      {n.name || '（未能解析名称）'}
                      {n.type && <span className="rounded bg-violet-500/15 px-1.5 text-[11px] text-violet-300">{n.type}</span>}
                      {est && <span className={`text-[11px] ${est.cls}`}>{est.label}</span>}
                    </div>
                    <div className="truncate font-mono text-[11px] text-slate-500">{n.url || (n.proxy ? JSON.stringify(n.proxy) : '')}</div>
                  </div>
                  <Btn icon={n.type === 'tailscale' || n.type === 'openvpn' ? Unplug : Trash2} danger busy={busy === 'node-d-' + n.index} onClick={() => removeManual(n)} />
                </div>
                {en && en.state !== 'connected' && (en.registration_url || en.message) && (
                  <div className="mt-1.5 rounded-md border border-amber-500/20 bg-amber-500/5 p-2 text-[12px] text-amber-100">
                    {en.message && <div>{en.message}</div>}
                    {en.registration_url && (
                      <div className="mt-1 flex items-center gap-2">
                        <code className="min-w-0 flex-1 truncate font-mono text-[11px]">{en.registration_url}</code>
                        <Btn
                          icon={Copy}
                          onClick={() => {
                            navigator.clipboard?.writeText(en.registration_url || '')
                            notify('注册链接已复制')
                          }}
                        />
                        <a href={en.registration_url} target="_blank" rel="noreferrer" className="rounded p-1 text-amber-200 hover:bg-amber-500/10">
                          <ExternalLink className="h-3.5 w-3.5" />
                        </a>
                      </div>
                    )}
                  </div>
                )}
              </div>
            )
          })}
          <div className="grid gap-2 px-4 py-3 text-xs sm:grid-cols-[160px_1fr_auto]">
            <input className="ui-input-sm" value={link.name} onChange={(e) => setLink({ ...link, name: e.target.value })} placeholder="名称（可选）" />
            <input
              className="ui-input-sm font-mono"
              value={link.url}
              onChange={(e) => setLink({ ...link, url: e.target.value })}
              onKeyDown={(e) => e.key === 'Enter' && link.url.trim() && addLink()}
              placeholder="vless:// vmess:// ss:// trojan:// hysteria2:// socks5:// http://..."
            />
            <button
              type="button"
              disabled={!link.url.trim() || busy === 'node-add'}
              onClick={addLink}
              className="inline-flex h-8 items-center justify-center gap-1 rounded-lg bg-indigo-600 px-3 font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
            >
              <Plus className="h-3.5 w-3.5" /> 添加
            </button>
          </div>
        </div>
      </Card>

      {vpn === 'tailscale' && <TailscaleSetupModal act={act} busy={busy} groups={ov.groups.map((g) => g.name)} onClose={() => setVpn(null)} />}
      {vpn === 'openvpn' && <OpenVPNSetupModal act={act} busy={busy} onClose={() => setVpn(null)} />}
      {vpn === 'json' && <TunnelJSONModal act={act} busy={busy} onClose={() => setVpn(null)} />}
    </div>
  )
}

// ---------------------------------------------------------------- VPN setup dialogs

const ACCESS_MODES = [
  { id: 'proxy', label: '代理入口' },
  { id: 'tun', label: 'TUN 路由' },
  { id: 'both', label: '两者' },
]

function AccessFields({ v, set }: { v: { access_mode: string; target: string; group_name: string; port: string }; set: (patch: any) => void }) {
  return (
    <>
      <Field label="访问方式" hint="代理入口：通过独立端口/分组使用；TUN 路由：开启 TUN 时把目标网段自动路由到该隧道">
        <Segmented value={v.access_mode} options={ACCESS_MODES} busy={false} onChange={(m) => set({ access_mode: m })} />
      </Field>
      {v.access_mode !== 'proxy' && (
        <Field label="目标 IP / CIDR" hint="TUN 模式下经此隧道访问的网段，例如 100.64.0.0/10 或 10.0.0.0/8">
          <input className="ui-input font-mono" value={v.target} onChange={(e) => set({ target: e.target.value })} />
        </Field>
      )}
      <div className="grid grid-cols-2 gap-3">
        <Field label="策略组名称（可选）">
          <input className="ui-input" value={v.group_name} onChange={(e) => set({ group_name: e.target.value })} placeholder="自动生成" />
        </Field>
        <Field label="代理入口端口（可选）">
          <input className="ui-input font-mono" value={v.port} onChange={(e) => set({ port: e.target.value })} placeholder="自动分配" />
        </Field>
      </div>
    </>
  )
}

function portOf(s: string): number | null {
  if (!s.trim()) return 0
  const n = Number.parseInt(s, 10)
  return n >= 1 && n <= 65535 ? n : null
}

function TailscaleSetupModal({ act, busy, groups, onClose }: { act: ActFn; busy: string; groups: string[]; onClose: () => void }) {
  const [v, setV] = useState({
    name: '',
    control_url: '',
    hostname: '',
    auth_mode: 'approval',
    auth_key: '',
    group_name: '',
    port: '',
    access_mode: 'proxy',
    target: '',
    accept_routes: true,
    udp: true,
    ephemeral: false,
    exit_node: '',
    exit_node_allow_lan_access: false,
    dialer_proxy: '',
    ip_version: 'ipv4-prefer',
  })
  const [err, setErr] = useState('')
  const set = (patch: any) => setV((x) => ({ ...x, ...patch }))
  const submit = async () => {
    const port = portOf(v.port)
    if (!v.name.trim()) return setErr('请填写节点名称')
    if (!v.control_url.trim()) return setErr('请填写控制服务器地址')
    if (v.auth_mode === 'auth-key' && !v.auth_key.trim()) return setErr('Auth Key 模式必须填写 auth-key')
    if (v.access_mode !== 'proxy' && !v.target.trim()) return setErr('TUN 访问方式必须填写目标 IP 或 CIDR')
    if (port === null) return setErr('代理入口端口必须为 1-65535，留空自动分配')
    setErr('')
    const body = {
      ...v,
      name: v.name.trim(),
      control_url: v.control_url.trim(),
      hostname: v.hostname.trim(),
      auth_key: v.auth_mode === 'auth-key' ? v.auth_key.trim() : '',
      group_name: v.group_name.trim(),
      port,
      target: v.target.trim(),
      exit_node: v.exit_node.trim(),
      exit_node_allow_lan_access: Boolean(v.exit_node.trim() && v.exit_node_allow_lan_access),
      dialer_proxy: v.dialer_proxy.trim(),
    }
    const r = await act('ts-setup', 'POST', '/tailscale/setups', body, '已创建 Tailscale 接入')
    if (r) onClose()
  }
  return (
    <Modal title="Tailscale / Headscale 接入" onClose={onClose} wide>
      <div className="rounded-lg border border-violet-500/20 bg-violet-500/5 p-2.5 text-[12px] text-violet-100/90">
        proxyd 以内嵌 tsnet 节点加入 Tailnet（无需本机安装 Tailscale 客户端），并把它作为一个出站节点使用。审批模式会给出注册链接，在控制台批准后自动生效。
      </div>
      <div className="grid grid-cols-2 gap-3">
        <Field label="节点名称">
          <input className="ui-input" value={v.name} onChange={(e) => set({ name: e.target.value })} placeholder="tailnet" />
        </Field>
        <Field label="设备主机名（可选）">
          <input className="ui-input font-mono" value={v.hostname} onChange={(e) => set({ hostname: e.target.value })} placeholder="proxyd" />
        </Field>
      </div>
      <Field label="控制服务器" hint="官方 Tailscale 填 https://controlplane.tailscale.com；Headscale 填你的服务地址">
        <input className="ui-input font-mono" value={v.control_url} onChange={(e) => set({ control_url: e.target.value })} placeholder="https://hs.example.com" />
      </Field>
      <Field label="认证方式">
        <Segmented
          value={v.auth_mode}
          busy={false}
          onChange={(m) => set({ auth_mode: m })}
          options={[
            { id: 'approval', label: '注册链接审批' },
            { id: 'auth-key', label: 'Auth Key' },
          ]}
        />
      </Field>
      {v.auth_mode === 'auth-key' && (
        <Field label="Auth Key">
          <input className="ui-input font-mono" type="password" value={v.auth_key} onChange={(e) => set({ auth_key: e.target.value })} />
        </Field>
      )}
      <AccessFields v={v} set={set} />
      <details className="rounded-lg border border-slate-800 p-3">
        <summary className="cursor-pointer text-slate-300">高级选项</summary>
        <div className="mt-3 space-y-3">
          <div className="grid grid-cols-2 gap-3">
            <Field label="出口节点（可选）">
              <input className="ui-input font-mono" value={v.exit_node} onChange={(e) => set({ exit_node: e.target.value })} placeholder="100.64.0.1 或节点名" />
            </Field>
            <Field label="前置代理（可选）" hint="经该出口连接控制服务器与 DERP">
              <select className="ui-select" value={v.dialer_proxy} onChange={(e) => set({ dialer_proxy: e.target.value })}>
                <option value="">直连</option>
                {groups.map((g) => (
                  <option key={g}>{g}</option>
                ))}
              </select>
            </Field>
          </div>
          <Field label="IP 版本">
            <select className="ui-select" value={v.ip_version} onChange={(e) => set({ ip_version: e.target.value })}>
              {['ipv4-prefer', 'ipv6-prefer', 'dual', 'ipv4', 'ipv6'].map((x) => (
                <option key={x}>{x}</option>
              ))}
            </select>
          </Field>
          <div className="space-y-2">
            <Check checked={v.accept_routes} onChange={(x) => set({ accept_routes: x })}>
              接收子网路由
            </Check>
            <Check checked={v.udp} onChange={(x) => set({ udp: x })}>
              允许 UDP
            </Check>
            <Check checked={v.ephemeral} onChange={(x) => set({ ephemeral: x })}>
              临时节点（离线后自动从 Tailnet 移除）
            </Check>
            {v.exit_node.trim() && (
              <Check checked={v.exit_node_allow_lan_access} onChange={(x) => set({ exit_node_allow_lan_access: x })}>
                使用出口节点时仍允许访问局域网
              </Check>
            )}
          </div>
        </div>
      </details>
      {err && <div className="text-rose-400">{err}</div>}
      <ModalActions busy={busy === 'ts-setup'} onCancel={onClose} onOk={submit} okLabel="创建接入" />
    </Modal>
  )
}

interface OVPNPreview {
  server: string
  port: number
  proto: string
  has_ca: boolean
  has_client_certificate: boolean
  requires_user_password: boolean
  requires_private_key_passphrase: boolean
  warnings?: string[]
}

function OpenVPNSetupModal({ act, busy, onClose }: { act: ActFn; busy: string; onClose: () => void }) {
  const [v, setV] = useState({ name: '', profile: '', username: '', password: '', private_key_passphrase: '', udp: true, group_name: '', port: '', access_mode: 'proxy', target: '' })
  const [preview, setPreview] = useState<OVPNPreview | null>(null)
  const [err, setErr] = useState('')
  const set = (patch: any) => setV((x) => ({ ...x, ...patch }))

  const load = async (profile: string) => {
    set({ profile })
    setPreview(null)
    if (!profile.trim()) return
    const p = await act<OVPNPreview>('ovpn-preview', 'POST', '/openvpn/import', { profile })
    if (p && p.server) setPreview(p)
  }
  const submit = async () => {
    const port = portOf(v.port)
    if (!v.name.trim()) return setErr('请填写节点名称')
    if (!preview) return setErr('请先导入有效的 .ovpn 配置')
    if (preview.requires_user_password && (!v.username.trim() || !v.password)) return setErr('该配置需要填写用户名和密码')
    if (preview.requires_private_key_passphrase && !v.private_key_passphrase) return setErr('该配置的私钥已加密，请填写私钥口令')
    if (v.access_mode !== 'proxy' && !v.target.trim()) return setErr('TUN 访问方式必须填写目标 IP 或 CIDR')
    if (port === null) return setErr('代理入口端口必须为 1-65535，留空自动分配')
    setErr('')
    const r = await act('ovpn-setup', 'POST', '/openvpn/setups', { ...v, name: v.name.trim(), username: v.username.trim(), group_name: v.group_name.trim(), port, target: v.target.trim() }, '已创建 OpenVPN 接入')
    if (r) onClose()
  }
  return (
    <Modal title="OpenVPN 接入" onClose={onClose} wide>
      <Field label="节点名称">
        <input className="ui-input" value={v.name} onChange={(e) => set({ name: e.target.value })} placeholder="office-vpn" />
      </Field>
      <Field label=".ovpn 配置" hint="粘贴内容或选择文件；证书需内嵌在配置中">
        <textarea className="ui-input h-32 font-mono text-[12px]" value={v.profile} onChange={(e) => set({ profile: e.target.value })} onBlur={(e) => load(e.target.value)} />
        <input
          type="file"
          accept=".ovpn,.conf,text/plain"
          className="mt-1.5 text-[12px] text-slate-400"
          onChange={async (e) => {
            const f = e.target.files?.[0]
            if (f) load(await f.text())
          }}
        />
      </Field>
      {preview && (
        <div className="rounded-lg border border-slate-800 bg-slate-950/50 p-2.5 text-[12px] text-slate-300">
          服务器 <span className="font-mono">{preview.server}:{preview.port}</span> · {preview.proto} · {preview.has_ca ? '含 CA' : '缺少 CA'}
          {preview.has_client_certificate && ' · 含客户端证书'}
          {preview.warnings?.map((w, i) => (
            <div key={i} className="text-amber-300">
              · {w}
            </div>
          ))}
        </div>
      )}
      {preview?.requires_user_password && (
        <div className="grid grid-cols-2 gap-3">
          <Field label="用户名">
            <input className="ui-input" value={v.username} onChange={(e) => set({ username: e.target.value })} />
          </Field>
          <Field label="密码">
            <input className="ui-input" type="password" value={v.password} onChange={(e) => set({ password: e.target.value })} />
          </Field>
        </div>
      )}
      {preview?.requires_private_key_passphrase && (
        <Field label="私钥口令">
          <input className="ui-input" type="password" value={v.private_key_passphrase} onChange={(e) => set({ private_key_passphrase: e.target.value })} />
        </Field>
      )}
      <AccessFields v={v} set={set} />
      <Check checked={v.udp} onChange={(x) => set({ udp: x })}>
        允许 UDP
      </Check>
      {err && <div className="text-rose-400">{err}</div>}
      <ModalActions busy={busy === 'ovpn-setup' || busy === 'ovpn-preview'} onCancel={onClose} onOk={submit} okLabel="创建接入" />
    </Modal>
  )
}

function TunnelJSONModal({ act, busy, onClose }: { act: ActFn; busy: string; onClose: () => void }) {
  const [name, setName] = useState('')
  const [type, setType] = useState('wireguard')
  const [json, setJson] = useState('{\n  "server": "",\n  "port": 51820\n}')
  const [err, setErr] = useState('')
  const submit = async () => {
    let extra: any
    try {
      extra = JSON.parse(json)
    } catch {
      return setErr('出站 JSON 解析失败')
    }
    if (!extra || typeof extra !== 'object' || Array.isArray(extra)) return setErr('出站 JSON 必须是对象')
    if (!name.trim()) return setErr('请填写节点名称')
    setErr('')
    if (await act('tunnel-add', 'POST', '/manual-nodes', { proxy: { ...extra, name: name.trim(), type }, name: name.trim() }, '隧道节点已添加')) onClose()
  }
  return (
    <Modal title="其他隧道节点" onClose={onClose}>
      <div className="grid grid-cols-2 gap-3">
        <Field label="节点名称">
          <input className="ui-input" value={name} onChange={(e) => setName(e.target.value)} />
        </Field>
        <Field label="类型">
          <select className="ui-select" value={type} onChange={(e) => setType(e.target.value)}>
            {['wireguard', 'zerotier', 'ssh'].map((t) => (
              <option key={t}>{t}</option>
            ))}
          </select>
        </Field>
      </div>
      <Field label="mihomo 出站参数（JSON）" hint="name 与 type 由上方字段填写；其余字段按 mihomo 文档填写">
        <textarea className="ui-input h-40 font-mono text-[12px]" value={json} onChange={(e) => setJson(e.target.value)} />
      </Field>
      {err && <div className="text-rose-400">{err}</div>}
      <ModalActions busy={busy === 'tunnel-add'} onCancel={onClose} onOk={submit} okLabel="添加" />
    </Modal>
  )
}
