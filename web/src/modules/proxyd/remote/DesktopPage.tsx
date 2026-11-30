import { useState } from 'react'
import { AlertTriangle, Loader2, Monitor, MonitorPlay, Pencil, Plus, RefreshCw, Square, Trash2, Zap } from 'lucide-react'
import { useShell } from '../../../shell/context'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, Segmented, StatGrid, StatTile, RowMenu, Tag } from '../../../ui/kit'
import { downloadRaw, useAct, useProxydGet } from '../shared'
import { RemoteModuleOff, useRemoteModule } from './RemoteAccessPage'
import { formatTime, maskSecret, pathLabel, type DesktopConnection, type DesktopService, type DesktopSession, type DesktopStatus, type RemotePeer } from './types'
import { Dialog, Field, Switch } from './ui'

const DEFAULT_PORT = { rdp: 3389, vnc: 5900 } as const
const QUALITY: Record<string, string> = { balanced: '均衡', smooth: '流畅优先', high: '画质优先' }
type Tab = 'client' | 'server'

export function DesktopPage({ active }: { active: boolean }) {
  const gate = useRemoteModule(active)
  const on = active && gate.loaded && gate.enabled
  const desk = useProxydGet<DesktopStatus>('/desktop', on, 4000)
  const peers = useProxydGet<{ remotes: RemotePeer[] }>('/remote/remotes', on)
  const { busy, act } = useAct(desk.load)
  const { notify, confirm } = useShell()
  const [tab, setTab] = useState<Tab>('client')
  const [editing, setEditing] = useState<DesktopConnection | 'new' | null>(null)
  const [launching, setLaunching] = useState('')

  if (!gate.loaded) return <Loader2 className="h-5 w-5 animate-spin text-muted" />
  if (!gate.enabled) {
    return <RemoteModuleOff title="远程桌面" busy={gate.busy === 'on'} onEnable={() => gate.act('on', 'POST', '/modules/remote', { enabled: true }, '远程访问模块已启用')} />
  }

  const st = desk.data
  const conns = st?.connections || []
  const sessions = st?.sessions || []
  const services = st?.services || []
  const remotes = peers.data?.remotes || []

  const launch = async (s: DesktopSession) => {
    if (s.launch_kind === 'download') {
      await downloadRaw(`/desktop/sessions/${encodeURIComponent(s.id)}/rdp`, `${s.connection_name || 'proxyd'}.rdp`).catch((e) => notify(e.message, true))
    } else {
      window.location.assign(s.launch_url)
    }
  }
  const start = async (c: DesktopConnection) => {
    setLaunching(c.name)
    const s = await act<DesktopSession>('start-' + c.name, 'POST', '/desktop/sessions', { connection: c.name })
    setLaunching('')
    if (s?.id) {
      notify(`已在 ${s.local_address} 建立临时转发`)
      launch(s)
    }
  }
  const remove = (c: DesktopConnection) =>
    confirm({
      title: `删除桌面连接「${c.name}」？`,
      description: '只删除保存的连接档案；正在进行的会话不受影响。',
      danger: true,
      confirmLabel: '删除',
      onConfirm: async () => void act('cdel', 'DELETE', `/desktop/connections/${encodeURIComponent(c.name)}`, undefined, '桌面连接已删除'),
    })
  const stop = (s: DesktopSession) => act('stop-' + s.id, 'DELETE', `/desktop/sessions/${encodeURIComponent(s.id)}`, undefined, '会话已结束')

  return (
    <Page>
      <PageHeader
        title="远程桌面"
        description="经 tailcat 隧道用系统自带的 RDP / VNC 客户端访问其他设备；proxyd 在本机建立临时回环转发并帮你拉起客户端。"
        meta={st && <span>会话空闲 {st.session_idle_timeout} 后回收 · 最长 {st.session_max_lifetime}</span>}
        actions={
          <>
            <button type="button" onClick={() => desk.load()} className="ui-btn ui-btn-lg">
              <RefreshCw className="h-4 w-4" /> 刷新
            </button>
            {tab === 'client' && (
              <button type="button" onClick={() => setEditing('new')} className="ui-btn ui-btn-primary ui-btn-lg">
                <Plus className="h-4 w-4" /> 新建连接
              </button>
            )}
          </>
        }
      />

      {desk.err && !st && <Notice tone="error" icon={AlertTriangle}>无法读取远程桌面状态：{desk.err}</Notice>}
      {st && !st.remote_enabled && (
        <Notice tone="warn" icon={AlertTriangle}>远程连接服务未开启：可以连接别人的桌面，但其他设备无法访问本机的桌面服务。可在「远程访问 → 本机服务」开启。</Notice>
      )}

      {st && (
        <StatGrid>
          <StatTile label="活动会话" icon={MonitorPlay} value={sessions.length} tone={sessions.length ? 'ok' : 'neutral'} hint={`${sessions.reduce((n, s) => n + (s.active_connections || 0), 0)} 个客户端连接`} />
          <StatTile label="保存的连接" icon={Monitor} value={conns.length} hint={`${remotes.length} 台远程设备可用`} onClick={() => setTab('client')} />
          {services.map((s) => (
            <StatTile
              key={s.protocol}
              label={`本机 ${s.name}`}
              icon={Zap}
              value={<span className="text-[22px]">{s.exposed ? '已暴露' : '未暴露'}</span>}
              tone={s.exposed ? (s.listening ? 'ok' : 'warn') : 'neutral'}
              hint={`端口 ${s.port} · ${s.listening ? '服务在监听' : '未检测到服务'}`}
              onClick={() => setTab('server')}
            />
          ))}
        </StatGrid>
      )}

      <Segmented
        value={tab}
        onChange={setTab}
        options={[
          { value: 'client', label: '连接其他设备', count: conns.length },
          { value: 'server', label: '本机桌面服务' },
        ]}
      />

      {!st ? null : tab === 'server' ? (
        <div className="grid gap-4 lg:grid-cols-2">
          {services.map((s) => (
            <ServiceCard key={s.protocol} s={s} act={act} busy={busy} />
          ))}
        </div>
      ) : (
        <>
          {sessions.length > 0 && (
            <Card flush title="活动会话" description="会话对应本机的临时回环端口；空闲超时或手动结束后端口关闭。">
              <div className="overflow-x-auto">
                <table className="ui-table min-w-[820px]">
                  <thead>
                    <tr>
                      <th>连接</th>
                      <th>本机地址</th>
                      <th>链路</th>
                      <th>开始时间</th>
                      <th className="w-20 text-right">连接数</th>
                      <th className="w-px text-right">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {sessions.map((s) => (
                      <tr key={s.id}>
                        <td>
                          <div className="flex items-center gap-2">
                            <span className="font-medium text-ink">{s.connection_name || '临时会话'}</span>
                            <Tag>{s.protocol.toUpperCase()}</Tag>
                          </div>
                          {s.username && <div className="text-[12px] text-muted">{s.username}</div>}
                        </td>
                        <td className="font-mono text-[12.5px] text-ink">{s.local_address}</td>
                        <td>
                          {s.transport_error ? (
                            <span title={s.transport_error}>
                              <Pill tone="error" dot>
                                链路异常
                              </Pill>
                            </span>
                          ) : s.warming ? (
                            <Pill tone="warn" dot>
                              预热中
                            </Pill>
                          ) : (
                            <Pill tone={s.path === 'derp' ? 'warn' : 'ok'} dot>
                              {pathLabel(s)}
                              {s.rtt_ms ? ` · ${s.rtt_ms}ms` : ''}
                            </Pill>
                          )}
                          <div className="mt-1 text-[11px] text-muted-soft">{s.udp_enabled ? 'UDP 加速' : '仅 TCP'}</div>
                        </td>
                        <td className="whitespace-nowrap text-[12px] text-muted">{formatTime(s.started_at)}</td>
                        <td className="text-right font-mono tabular-nums text-ink">{s.active_connections}</td>
                        <td>
                          <div className="flex justify-end gap-1">
                            <button type="button" onClick={() => launch(s)} className="ui-btn h-8">
                              <MonitorPlay className="h-3.5 w-3.5" /> {s.launch_kind === 'download' ? '下载 .rdp' : '打开'}
                            </button>
                            <button type="button" disabled={busy === 'stop-' + s.id} onClick={() => stop(s)} className="ui-btn h-8">
                              <Square className="h-3 w-3" /> 结束
                            </button>
                          </div>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </Card>
          )}

          <Card flush title="桌面连接" description="保存常用的远程桌面目标，一键建立会话。">
            {conns.length === 0 ? (
              <div className="p-5">
                <EmptyState
                  icon={Monitor}
                  title="还没有桌面连接"
                  description={remotes.length ? '选择一台远程设备和协议，保存后即可一键连接。' : '先在「远程访问 → 设备」添加远程设备的 token。'}
                  action={
                    <button type="button" onClick={() => setEditing('new')} className="ui-btn">
                      <Plus className="h-4 w-4" /> 新建连接
                    </button>
                  }
                />
              </div>
            ) : (
              <div className="overflow-x-auto">
                <table className="ui-table min-w-[720px]">
                  <thead>
                    <tr>
                      <th>名称</th>
                      <th>目标</th>
                      <th>用户</th>
                      <th>画质</th>
                      <th className="w-px text-right">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {conns.map((c) => (
                      <tr key={c.name}>
                        <td>
                          <div className="flex items-center gap-2">
                            <span className="font-medium text-ink">{c.name}</span>
                            <Tag>{c.protocol.toUpperCase()}</Tag>
                          </div>
                        </td>
                        <td className="font-mono text-[12.5px] text-body">
                          {maskSecret(c.remote)}:{c.remote_port}
                        </td>
                        <td className="text-body">{c.username || <span className="text-muted-soft">—</span>}</td>
                        <td className="text-body">{QUALITY[c.quality || 'balanced'] || c.quality}</td>
                        <td>
                          <div className="flex items-center justify-end gap-1">
                            <button type="button" disabled={launching === c.name} onClick={() => start(c)} className="ui-btn ui-btn-primary h-8">
                              {launching === c.name ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <MonitorPlay className="h-3.5 w-3.5" />} 连接
                            </button>
                            <RowMenu
                              items={[
                                { label: '编辑', icon: Pencil, onClick: () => setEditing(c) },
                                { label: '删除', icon: Trash2, danger: true, separator: true, onClick: () => remove(c) },
                              ]}
                            />
                          </div>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Card>
        </>
      )}

      {editing && <ConnectionDialog initial={editing === 'new' ? null : editing} remotes={remotes} act={act} busy={busy} onClose={() => setEditing(null)} />}
    </Page>
  )
}

function ServiceCard({ s, act, busy }: { s: DesktopService; act: ReturnType<typeof useAct>['act']; busy: string }) {
  const [port, setPort] = useState(String(s.port))
  const p = Number(port)
  const valid = Number.isInteger(p) && p > 0 && p < 65536
  const key = 'svc-' + s.protocol
  return (
    <Card
      title={`${s.name}（${s.protocol.toUpperCase()}）`}
      description={s.protocol === 'rdp' ? 'Windows 远程桌面、xrdp 或 GNOME 远程桌面。' : 'macOS 屏幕共享、TigerVNC、wayvnc 等 VNC 服务。'}
      actions={
        <Switch
          label={`暴露本机 ${s.name}`}
          checked={s.exposed}
          busy={busy === key}
          disabled={!valid}
          onChange={(v) => act(key, 'POST', `/desktop/services/${s.protocol}`, { port: p, exposed: v }, v ? `已经隧道暴露 ${s.name}` : `已取消暴露 ${s.name}`)}
        />
      }
    >
      <div className="flex flex-wrap items-center gap-2">
        <Pill tone={s.listening ? 'ok' : 'neutral'} dot>
          {s.listening ? `端口 ${s.port} 有服务在监听` : `端口 ${s.port} 未检测到服务`}
        </Pill>
        {s.exposed && !s.listening && <span className="text-[12px] text-tone-warn">已暴露，但本机桌面服务似乎没有运行。</span>}
      </div>
      <form
        className="mt-4 flex items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault()
          if (valid) act(key, 'POST', `/desktop/services/${s.protocol}`, { port: p, exposed: s.exposed }, '端口已保存')
        }}
      >
        <label className="block">
          <span className="ui-label">本机端口</span>
          <input className="ui-input h-9 w-32 font-mono" inputMode="numeric" value={port} onChange={(e) => setPort(e.target.value)} />
        </label>
        <button type="submit" disabled={!valid || p === s.port || busy === key} className="ui-btn h-9">
          保存
        </button>
        {s.port !== s.default_port && (
          <button type="button" onClick={() => setPort(String(s.default_port))} className="ui-btn ui-btn-ghost h-9">
            默认 {s.default_port}
          </button>
        )}
      </form>
    </Card>
  )
}

function ConnectionDialog({
  initial,
  remotes,
  act,
  busy,
  onClose,
}: {
  initial: DesktopConnection | null
  remotes: RemotePeer[]
  act: ReturnType<typeof useAct>['act']
  busy: string
  onClose: () => void
}) {
  const [c, setC] = useState<DesktopConnection>(
    initial || { name: '', remote: remotes[0]?.name || '', protocol: 'rdp', remote_port: DEFAULT_PORT.rdp, username: '', quality: 'balanced' },
  )
  const known = remotes.some((r) => r.name === c.remote)
  const [rawToken, setRawToken] = useState(!known && Boolean(initial))
  const ok = c.name.trim() && c.remote.trim() && c.remote_port > 0 && c.remote_port < 65536
  const save = async () => {
    const body = { ...c, name: c.name.trim(), remote: c.remote.trim(), username: c.username?.trim() || '' }
    const r = initial
      ? await act('csave', 'PUT', `/desktop/connections/${encodeURIComponent(initial.name)}`, body, '桌面连接已更新')
      : await act('csave', 'POST', '/desktop/connections', body, '桌面连接已保存')
    if (r) onClose()
  }
  return (
    <Dialog
      title={initial ? `编辑「${initial.name}」` : '新建桌面连接'}
      description="密码不会保存；首次连接时由系统的远程桌面客户端询问。"
      onClose={onClose}
      footer={
        <>
          <button type="button" onClick={onClose} className="ui-btn ui-btn-ghost">
            取消
          </button>
          <button type="button" disabled={!ok || busy === 'csave'} onClick={save} className="ui-btn ui-btn-primary">
            {busy === 'csave' && <Loader2 className="h-3.5 w-3.5 animate-spin" />} 保存
          </button>
        </>
      }
    >
      <Field label="名称">
        <input autoFocus className="ui-input" value={c.name} onChange={(e) => setC({ ...c, name: e.target.value })} placeholder="例如：办公室 Windows" />
      </Field>
      <Field label="远程设备">
        {rawToken ? (
          <textarea className="ui-textarea font-mono text-[12px]" rows={2} value={c.remote} onChange={(e) => setC({ ...c, remote: e.target.value })} placeholder="tc…" />
        ) : (
          <select className="ui-select" value={c.remote} onChange={(e) => (e.target.value === '__token' ? (setRawToken(true), setC({ ...c, remote: '' })) : setC({ ...c, remote: e.target.value }))}>
            {remotes.length === 0 && <option value="">（尚无保存的设备）</option>}
            {remotes.map((r) => (
              <option key={r.name} value={r.name}>
                {r.name}
              </option>
            ))}
            <option value="__token">直接填写 token…</option>
          </select>
        )}
      </Field>
      <div className="grid grid-cols-2 gap-3">
        <Field label="协议">
          <Segmented
            value={c.protocol}
            onChange={(v) => setC({ ...c, protocol: v, remote_port: c.remote_port === DEFAULT_PORT[c.protocol] ? DEFAULT_PORT[v] : c.remote_port })}
            options={[
              { value: 'rdp', label: 'RDP' },
              { value: 'vnc', label: 'VNC' },
            ]}
          />
        </Field>
        <Field label="远端端口">
          <input className="ui-input font-mono" inputMode="numeric" value={c.remote_port || ''} onChange={(e) => setC({ ...c, remote_port: Number(e.target.value) || 0 })} />
        </Field>
      </div>
      <div className="grid grid-cols-2 gap-3">
        <Field label="用户名（可选）">
          <input className="ui-input" value={c.username || ''} onChange={(e) => setC({ ...c, username: e.target.value })} />
        </Field>
        <Field label="画质">
          <select className="ui-select" value={c.quality || 'balanced'} onChange={(e) => setC({ ...c, quality: e.target.value })}>
            {Object.entries(QUALITY).map(([v, l]) => (
              <option key={v} value={v}>
                {l}
              </option>
            ))}
          </select>
        </Field>
      </div>
    </Dialog>
  )
}

