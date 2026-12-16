import { useEffect, useState } from 'react'
import { PathPickButton } from '../../../ui/PathPickButton'
import { ArrowUpCircle, FileCode2, FileInput, Globe, Settings2, Laptop, Loader2, Play, RefreshCw, RotateCw, ScrollText, Search, Server, Square, Trash2, Upload, X } from 'lucide-react'
import { CopyText } from './ConnectGuide'
import { FrpLogsModal } from './FrpOpsModals'
import { QuickExposeModal } from './QuickExposeModal'
import { api } from '../../../api'
import { useShell } from '../../../shell/context'
import { openDeployHost } from '../../../shell/live'
import { ClientSettingsModal } from './ClientSettings'
import { ClientExtraEditor, LocalImportModal, type LocalDetection } from './LocalImport'
import { EmptyState, Notice, Page, PageHeader, Pill, RowMenu, Segmented, Tag } from '../../../ui/kit'
import { type FrpServer, type FrpClient, CLIENT_STATE, clientLabel, serverLabel, ClientName, ServerName, type FrpData, useLivePolling, Modal, HostPicker, LoadingOrError } from './FrpPages'

const FRP_CLIENTS = { module: 'network', tab: 'frp-clients' }

export function FrpClientsTab({ data, active }: { data: FrpData; active: boolean }) {
  const { notify, confirm } = useShell()
  const [picker, setPicker] = useState(false)
  const [localForm, setLocalForm] = useState(false)
  const [importing, setImporting] = useState(false)
  const [exposing, setExposing] = useState(false)
  const [settingsOf, setSettingsOf] = useState<FrpClient | null>(null)
  const [extraOf, setExtraOf] = useState<FrpClient | null>(null)
  const [logsOf, setLogsOf] = useState<FrpClient | null>(null)
  const [query, setQuery] = useState('')
  const [config, setConfig] = useState<{ client: FrpClient; path: string; config: string } | null>(null)
  const [busy, setBusy] = useState('')
  useLivePolling(data, active, 'clients')
  const { ov, clientLive } = data
  if (!ov) return <LoadingOrError data={data} />
  const hasLocal = ov.clients.some((c) => c.local)

  const act = async (c: FrpClient, key: string, fn: () => Promise<any>, ok?: string) => {
    setBusy(c.id + key)
    try {
      const r = await fn()
      notify(r?.warning || r?.note || ok || '完成', Boolean(r?.warning))
      data.refreshLive(ov, 'clients')
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setBusy('')
    }
  }
  const control = (c: FrpClient, action: string) =>
    act(c, action, () => api(`/api/frp/clients/${c.id}/control`, { method: 'POST', body: JSON.stringify({ action }) }), '已执行')
  const showConfig = async (c: FrpClient) => {
    try {
      const r = await api<{ path: string; config: string }>(`/api/frp/clients/${c.id}/config`)
      setConfig({ client: c, ...r })
    } catch (e: any) {
      notify(e.message, true)
    }
  }
  const remove = (c: FrpClient) => {
    const n = ov.proxies.filter((p) => p.client_id === c.id).length
    confirm({
      title: `删除客户端 ${clientLabel(c)}`,
      description: `从 Dashbord 中移除该客户端及其 ${n} 条隧道记录。`,
      options: [{ id: 'uninstall', label: '同时停止并卸载 frpc', hint: '配置文件保留为 frpc.toml.removed', danger: true }],
      confirmLabel: '删除',
      danger: true,
      onConfirm: async (checked) => {
        try {
          const r = await api<{ warning?: string }>(`/api/frp/clients/${c.id}${checked.uninstall ? '?uninstall=1' : ''}`, { method: 'DELETE' })
          notify(r?.warning || '已删除客户端', Boolean(r?.warning))
          data.refresh()
        } catch (e: any) {
          notify(e.message, true)
        }
      },
    })
  }

  return (
    <Page>
      <PageHeader
        title="frp 客户端"
        description="客户端 = 运行在某台机器上的 frpc 程序，每台机器一个，负责连接服务端；隧道是它上面的一条条端口映射。在「隧道」页新建时选择还没装客户端的机器会自动安装。"
        actions={
          <>
            <button className="ui-btn" disabled={data.refreshing} onClick={() => data.refreshLive(ov, 'clients')}>
              <RefreshCw className={`h-3.5 w-3.5 ${data.refreshing ? 'animate-spin' : ''}`} /> 刷新
            </button>
            <button className="ui-btn" onClick={() => setPicker(true)}>
              <Server className="h-3.5 w-3.5" /> 远程机器安装
            </button>
            <button
              className="ui-btn"
              disabled={hasLocal || Boolean(ov.local_unsupported)}
              title={ov.local_unsupported || (hasLocal ? '本机已有 Dashbord 管理的 frpc；如需改为导入，请先删除它' : '本机已经装了 frpc？导入它的配置，继续使用已安装的 frpc')}
              onClick={() => setImporting(true)}
            >
              <FileInput className="h-3.5 w-3.5" /> 导入本机已有 frpc
            </button>
            <button
              className="ui-btn ui-btn-primary"
              disabled={Boolean(ov.local_unsupported)}
              title={ov.local_unsupported || undefined}
              onClick={() => setLocalForm(true)}
            >
              <Laptop className="h-3.5 w-3.5" /> {hasLocal ? '新增 / 重装本机 frpc' : '本机安装 frpc'}
            </button>
          </>
        }
      />
      {ov.servers.length === 0 && (
        <Notice tone="info">
          当前还没有登记 frps 服务端：可以直接点「本机安装 frpc」或「远程机器安装」在表单里填写外部服务端地址；也可以在「服务端」页安装 / 添加外部服务端，或「导入本机已有 frpc」。
        </Notice>
      )}
      {ov.clients.length === 0 ? (
        <EmptyState
          icon={Laptop}
          title="还没有客户端"
          description="在本机或远程机器上直接安装 frpc（支持连接已登记或外部 frps），或导入本机已有的 frpc 后，就可以在「隧道」页添加端口映射。"
          action={
            <div className="flex flex-wrap justify-center gap-2">
              {!ov.local_unsupported && (
                <>
                  <button className="ui-btn ui-btn-primary" onClick={() => setLocalForm(true)}>
                    <Laptop className="h-3.5 w-3.5" /> 本机安装 frpc
                  </button>
                  <button className="ui-btn" onClick={() => setImporting(true)}>
                    <FileInput className="h-3.5 w-3.5" /> 导入本机已有 frpc
                  </button>
                </>
              )}
              <button className="ui-btn" onClick={() => setPicker(true)}>
                <Server className="h-3.5 w-3.5" /> 远程机器安装
              </button>
            </div>
          }
        />
      ) : (
        <div className="space-y-3">
          {ov.clients.length > 2 && (
            <div className="relative max-w-xs">
              <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
              <input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="搜索客户端、服务端..." className="ui-input-sm pl-8 pr-7" />
              {query && (
                <button type="button" onClick={() => setQuery('')} className="absolute right-2 top-1/2 -translate-y-1/2 text-muted hover:text-ink" aria-label="清空">
                  <X className="h-3.5 w-3.5" />
                </button>
              )}
            </div>
          )}
          <div className="ui-card overflow-x-auto">
          <table className="ui-table min-w-[760px]">
            <thead>
              <tr>
                <th>客户端</th>
                <th>服务端</th>
                <th>状态</th>
                <th>隧道</th>
                <th className="text-right">操作</th>
              </tr>
            </thead>
            <tbody>
              {ov.clients
                .filter((c) => {
                  if (!query.trim()) return true
                  const q = query.trim().toLowerCase()
                  return `${c.local ? '本机' : ''} ${c.host_name || ''} ${c.name} ${c.server_addr || ''} ${c.server_name || ''}`.toLowerCase().includes(q)
                })
                .map((c) => {
                const live = clientLive[c.id]
                const st = CLIENT_STATE[live?.state || 'unknown']
                const total = ov.proxies.filter((p) => p.client_id === c.id && p.enabled && p.type !== 'visitor').length
                const running = live?.proxies?.filter((p) => p.status === 'running').length ?? 0
                const isRunning = live?.state === 'running'
                return (
                  <tr key={c.id}>
                    <td>
                      <div className="flex items-center gap-2">
                        {c.local ? <Laptop className="h-4 w-4 text-muted" /> : <Server className="h-4 w-4 text-muted" />}
                        <ClientName c={c} className="font-medium text-ink" />
                        {c.name ? <Tag mono>{c.name}</Tag> : <Tag>无 user 前缀</Tag>}
                        {c.version && <Tag mono>v{c.version}</Tag>}
                        {c.bin_path && (
                          <span title={`使用已安装的 ${c.bin_path}`}>
                            <Tag mono>{c.bin_path}</Tag>
                          </span>
                        )}
                        {c.extra && (
                          <span title="导入时保留的原有配置（visitor、插件、传输选项等），原样写入 frpc.toml">
                            <Tag>含保留配置</Tag>
                          </span>
                        )}
                      </div>
                    </td>
                    <td className="font-mono text-[12px] text-muted">
                      {(() => {
                        const srv = ov.servers.find((s) => s.id === c.server_id)
                        if (!srv || srv.external) return c.server_addr
                        return (
                          <>
                            <ServerName s={srv} />
                            <span className="ml-1">({c.server_addr})</span>
                          </>
                        )
                      })()}
                    </td>
                    <td>
                      {!live ? (
                        <Loader2 className="h-3.5 w-3.5 animate-spin text-muted" />
                      ) : (
                        <div className="space-y-0.5">
                          <Pill tone={live.error && isRunning ? 'warn' : st.tone} dot>
                            {st.label}
                          </Pill>
                          {live.error && <div className="max-w-[240px] whitespace-normal text-[11px] leading-snug text-tone-warn">{live.error}</div>}
                        </div>
                      )}
                    </td>
                    <td className="tabular-nums">
                      {isRunning ? (
                        <span className={running < total ? 'text-tone-warn' : 'text-body'}>
                          {running}/{total} 在线
                        </span>
                      ) : (
                        <span className="text-muted">{total} 条</span>
                      )}
                    </td>
                    <td>
                      <div className="flex items-center justify-end gap-1">
                        {isRunning ? (
                          <button className="ui-icon-btn" title="停止" disabled={busy.startsWith(c.id)} onClick={() => control(c, 'stop')}>
                            {busy === c.id + 'stop' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Square className="h-4 w-4" />}
                          </button>
                        ) : (
                          <button className="ui-icon-btn" title="启动" disabled={busy.startsWith(c.id)} onClick={() => control(c, 'start')}>
                            {busy === c.id + 'start' ? <Loader2 className="h-4 w-4 animate-spin" /> : <Play className="h-4 w-4" />}
                          </button>
                        )}
                        <RowMenu
                          items={[
                            ...(c.local && !ov.local_unsupported ? [{ label: '暴露本地 Web', icon: Globe, onClick: () => setExposing(true) }] : []),
                            { label: '配置（含附加 TOML）', icon: Settings2, onClick: () => setSettingsOf(c) },
                            { label: '查看 frpc.toml', icon: FileCode2, onClick: () => showConfig(c) },
                            { label: '查看运行日志', icon: ScrollText, onClick: () => setLogsOf(c) },
                            {
                              label: '重新推送配置',
                              icon: Upload,
                              onClick: () => act(c, 'apply', () => api(`/api/frp/clients/${c.id}/apply`, { method: 'POST' })),
                            },
                            { label: '重启', icon: RotateCw, onClick: () => control(c, 'restart') },
                            ...(!c.bin_path
                              ? [
                                  {
                                    label: '原地升级 frpc',
                                    icon: ArrowUpCircle,
                                    onClick: () =>
                                      confirm({
                                        title: `原地升级 frpc · ${clientLabel(c)}`,
                                        description: '将下载最新官方校验版 frpc 替换二进制并重启，保留全部隧道配置。',
                                        confirmLabel: '开始升级',
                                        onConfirm: () =>
                                          act(
                                            c,
                                            'upgrade',
                                            () => api(`/api/frp/clients/${c.id}/upgrade`, { method: 'POST', body: JSON.stringify({ version: 'latest' }) }),
                                            'frpc 已原地升级',
                                          ),
                                      }),
                                  },
                                ]
                              : []),
                            ...(c.local
                              ? []
                              : [{ label: '重新安装', icon: RotateCw, onClick: () => openDeployHost({ kind: 'frp', mode: 'frpc', hostId: c.host_id, from: FRP_CLIENTS }) }]),
                            { label: '删除', icon: Trash2, danger: true, separator: true, onClick: () => remove(c) },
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
        </div>
      )}
      {picker && <HostPicker mode="frpc" exclude={new Set(ov.clients.map((c) => c.host_id))} onClose={() => setPicker(false)} />}
      {localForm && <LocalInstall servers={ov.servers} current={ov.clients.find((c) => c.local)} onClose={() => setLocalForm(false)} onDone={data.refresh} />}
      {exposing && <QuickExposeModal open onClose={() => setExposing(false)} onExposed={() => void data.refresh()} />}
      {importing && <LocalImportModal onClose={() => setImporting(false)} onDone={data.refresh} />}
      {settingsOf && <ClientSettingsModal client={settingsOf} servers={ov.servers} onClose={() => setSettingsOf(null)} onSaved={data.refresh} />}
      {extraOf && <ClientExtraEditor client={extraOf} label={<ClientName c={extraOf} />} onClose={() => setExtraOf(null)} onSaved={data.refresh} />}
      {logsOf && (
        <FrpLogsModal
          title={<>frpc 运行日志 · <ClientName c={logsOf} /></>}
          endpoint={`/api/frp/clients/${logsOf.id}/logs`}
          onClose={() => setLogsOf(null)}
        />
      )}
      {config && (
        <Modal title={<>frpc 配置 · <ClientName c={config.client} /></>} onClose={() => setConfig(null)} wide>
          <div className="mb-2 flex items-center justify-between gap-2">
            <span className="font-mono text-muted">{config.path}</span>
            <CopyText text={config.config} label="复制配置" />
          </div>
          <pre className="overflow-auto rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[12px] leading-relaxed text-body">{config.config}</pre>
          <p className="mt-2 text-muted">该文件由 Dashbord 生成，可在客户端菜单「配置」中以表单修改参数，隧道请在「隧道」页修改；Token 与密码已隐藏。</p>
        </Modal>
      )}
    </Page>
  )
}

function LocalInstall({ servers, current, onClose, onDone }: { servers: FrpServer[]; current?: FrpClient; onClose: () => void; onDone: () => void }) {
  const { notify } = useShell()
  const [serverMode, setServerMode] = useState<'existing' | 'external'>(servers.length > 0 ? 'existing' : 'external')
  const [serverId, setServerId] = useState(current?.server_id || servers[0]?.id || '')
  const [extAddr, setExtAddr] = useState('')
  const [extPort, setExtPort] = useState('7000')
  const [extToken, setExtToken] = useState('')
  const [extSub, setExtSub] = useState('')
  const [createNew, setCreateNew] = useState(Boolean(current))
  const [name, setName] = useState(current ? '' : '')
  const [adminPort, setAdminPort] = useState(current ? '' : '7400')
  const [version, setVersion] = useState('latest')
  const [bin, setBin] = useState(current?.bin_path || '')
  const [binaries, setBinaries] = useState<LocalDetection['binaries'] | null>(null)
  const [busy, setBusy] = useState(false)
  const [log, setLog] = useState<string[]>([])
  const [err, setErr] = useState('')
  useEffect(() => {
    api<LocalDetection>('/api/frp/local/detect')
      .then((d) => setBinaries(d.binaries))
      .catch(() => setBinaries([]))
  }, [])
  const known = (binaries || []).some((b) => b.path === bin)
  const selectedServer = serverMode === 'existing' ? servers.find((s) => s.id === serverId) : undefined
  const canInstall = serverMode === 'existing' ? Boolean(serverId) : Boolean(extAddr.trim())
  const install = async () => {
    setBusy(true)
    setErr('')
    setLog([bin ? '正在安装...' : '正在安装，下载 frp 可能需要一点时间...'])
    try {
      const payload =
        serverMode === 'existing'
          ? { server_id: serverId, name, admin_port: Number(adminPort) || 0, version, bin_path: bin.trim(), create_new: createNew }
          : {
              external_server: { addr: extAddr.trim(), bind_port: Number(extPort) || 7000, token: extToken.trim(), subdomain_host: extSub.trim() },
              name,
              admin_port: Number(adminPort) || 0,
              version,
              bin_path: bin.trim(),
              create_new: createNew,
            }
      const r = await api<{ log: string[] }>('/api/frp/clients/local', {
        method: 'POST',
        body: JSON.stringify(payload),
      })
      setLog(r.log)
      notify('本机 frpc 已安装')
      onDone()
    } catch (e: any) {
      setErr(e.message)
      setLog([])
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal title={current ? (createNew ? '新增本机 frpc 实例' : '重装本机主 frpc') : '本机安装 frpc'} onClose={busy ? () => {} : onClose}>
      <fieldset disabled={busy} className="space-y-3">
        <p className="text-muted">
          以用户服务运行（Linux: systemd --user，macOS: LaunchAgent），不需要 root。{current && !createNew && '已有隧道会保留。'}
        </p>
        {current && (
          <div className="flex items-center justify-between rounded-lg border border-hairline-soft bg-surface/50 px-3 py-2">
            <span className="text-[12px] text-body">本机已有 frpc 实例</span>
            <Segmented
              value={createNew ? 'new' : 'reinstall'}
              onChange={(v) => setCreateNew(v === 'new')}
              options={[
                { value: 'new', label: '新增独立实例' },
                { value: 'reinstall', label: '重装主实例' },
              ]}
            />
          </div>
        )}
        <div className="space-y-2">
          <div className="flex items-center justify-between">
            <label className="ui-label mb-0">连接到服务端</label>
            {servers.length > 0 && (
              <Segmented
                value={serverMode}
                onChange={setServerMode}
                options={[
                  { value: 'existing', label: '已有服务端' },
                  { value: 'external', label: '填写外部服务端' },
                ]}
              />
            )}
          </div>
          {serverMode === 'existing' ? (
            <>
              <select className="ui-input" value={serverId} onChange={(e) => setServerId(e.target.value)}>
                {servers.map((s) => (
                  <option key={s.id} value={s.id}>
                    {serverLabel(s)} · {s.addr}:{s.bind_port}
                  </option>
                ))}
              </select>
              {selectedServer && selectedServer.has_token === false && (
                <div className="mt-2">
                  <Notice tone="warn">
                    {selectedServer.secret_unreadable
                      ? '该服务端的密钥无法解密（可能来自其他机器的数据），安装后的 frpc 不会写入 Token，可能无法连上服务端。建议先在「服务端」页补充 Token 或重新接管。'
                      : '该服务端记录没有 Token，安装后的 frpc 不会写入 auth.token；若服务端开启了 Token 认证将无法连接，请先在「服务端」页补充 Token。'}
                  </Notice>
                </div>
              )}
            </>
          ) : (
            <div className="space-y-2.5 rounded-lg border border-hairline-soft bg-surface p-3">
              <div className="grid grid-cols-3 gap-2.5">
                <div className="col-span-2">
                  <label className="ui-label">服务端地址（IP 或域名）</label>
                  <input className="ui-input font-mono" value={extAddr} onChange={(e) => setExtAddr(e.target.value)} placeholder="frp.example.com 或 1.2.3.4" />
                </div>
                <div>
                  <label className="ui-label">端口</label>
                  <input className="ui-input font-mono" value={extPort} onChange={(e) => setExtPort(e.target.value)} />
                </div>
              </div>
              <div className="grid grid-cols-2 gap-2.5">
                <div>
                  <label className="ui-label">Token（可选）</label>
                  <input
                    className="ui-input font-mono"
                    type="password"
                    autoComplete="new-password"
                    value={extToken}
                    onChange={(e) => setExtToken(e.target.value)}
                    placeholder="服务端 auth.token"
                  />
                </div>
                <div>
                  <label className="ui-label">HTTP 子域名根域（可选）</label>
                  <input className="ui-input font-mono" value={extSub} onChange={(e) => setExtSub(e.target.value)} placeholder="如 frp.example.com" />
                </div>
              </div>
              <div className="text-[12px] text-muted">安装成功后会自动登记为外部服务端，之后可在「服务端」页修改连接信息，在客户端菜单「配置」中以表单调整高级参数。</div>
            </div>
          )}
        </div>
        <div>
          <label className="ui-label">frpc 程序</label>
          <select className="ui-input" value={known || !bin ? bin : '__custom'} onChange={(e) => setBin(e.target.value === '__custom' ? bin || '/' : e.target.value)}>
            <option value="">下载官方版本到 Dashbord 数据目录</option>
            {(binaries || []).map((b) => (
              <option key={b.path} value={b.path} disabled={!b.usable}>
                使用已安装的 {b.path}
                {b.version ? ` (v${b.version})` : ''}
                {!b.usable ? ' — 版本过旧，需 ≥ 0.52' : ''}
              </option>
            ))}
            <option value="__custom">其他路径...</option>
          </select>
          {binaries === null && <div className="mt-1 text-[12px] text-muted">正在查找已安装的 frpc...</div>}
          {bin && !known && (
            <div className="mt-2 flex gap-2">
              <input className="ui-input font-mono" value={bin} onChange={(e) => setBin(e.target.value)} placeholder="/opt/homebrew/bin/frpc" />
              <PathPickButton title="选择 frpc 程序" current={bin} onPick={setBin} />
            </div>
          )}
        </div>
        <div className="grid grid-cols-3 gap-3">
          <div>
            <label className="ui-label">客户端标识（user）</label>
            <input className="ui-input font-mono" value={name} onChange={(e) => setName(e.target.value)} placeholder="留空 = 不加前缀" />
          </div>
          <div>
            <label className="ui-label">本地管理端口</label>
            <input className="ui-input font-mono" value={adminPort} onChange={(e) => setAdminPort(e.target.value)} />
          </div>
          <div>
            <label className="ui-label">frp 版本</label>
            <input className="ui-input font-mono" value={bin ? '使用已安装的' : version} disabled={Boolean(bin)} onChange={(e) => setVersion(e.target.value)} />
          </div>
        </div>
      </fieldset>
      {log.length > 0 && (
        <pre className="mt-3 max-h-48 overflow-auto rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[12px] text-body">{log.join('\n')}</pre>
      )}
      {err && <div className="mt-3 whitespace-pre-wrap text-tone-error">{err}</div>}
      <div className="mt-4 flex justify-end gap-2">
        {log.length > 0 && !busy && !err ? (
          <button className="ui-btn ui-btn-primary" onClick={onClose}>
            完成
          </button>
        ) : (
          <button className="ui-btn ui-btn-primary" disabled={busy || !canInstall} onClick={install}>
            {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Laptop className="h-3.5 w-3.5" />} 安装
          </button>
        )}
      </div>
    </Modal>
  )
}

// ---------- tunnels ----------
