import { useCallback, useEffect, useState } from 'react'
import { ArrowUpCircle, CheckCircle2, Pencil, Play, Plus, RefreshCw, Shield, ShieldCheck, Square, Trash2, Wrench, XCircle } from 'lucide-react'
import { raApi } from './api'
import { Card, Dialog, Notice, Pill, StatusDot, useLiveEvent, useShell } from './runtime'
import type { AccessPolicy, EnvironmentStatus, GatewayConfig, GatewayTaskState, TrustRecord } from './types'

/**
 * 远程访问环境检测、RDP 网关（guacd）运维、本机安全策略与信任指纹管理面板。
 * 所有策略、指纹与网关均仅本机生效，绝不随同步扩散。
 */
export function EnvironmentSecurityPane() {
  const { notify, confirm } = useShell()
  const [env, setEnv] = useState<EnvironmentStatus | null>(null)
  const [policy, setPolicy] = useState<AccessPolicy | null>(null)
  const [trusts, setTrusts] = useState<TrustRecord[]>([])
  const [savingPolicy, setSavingPolicy] = useState(false)

  // 中转授权新增表单
  const [grantTarget, setGrantTarget] = useState('')
  const [grantProtos, setGrantProtos] = useState<string[]>(['ssh', 'tailscale_ssh'])

  // 网关新增/编辑弹窗与运行中任务
  const [gwOpen, setGwOpen] = useState(false)
  const [editingGwId, setEditingGwId] = useState<string | null>(null)
  const [activeTask, setActiveTask] = useState<GatewayTaskState | null>(null)
  const [gwName, setGwName] = useState('本机 Docker guacd')
  const [gwKind, setGwKind] = useState<GatewayConfig['kind']>('docker')
  const [gwAddr, setGwAddr] = useState('127.0.0.1:4822')
  const [gwHostId, setGwHostId] = useState('')
  const [gwContainer, setGwContainer] = useState('dashbord-guacd')
  const [gwManaged, setGwManaged] = useState(true)
  const [gwDrive, setGwDrive] = useState(false)
  const [gwIdleStop, setGwIdleStop] = useState(0)
  const [gwPin, setGwPin] = useState('')
  const [quotasDraft, setQuotasDraft] = useState<AccessPolicy['quotas'] | null>(null)

  const load = useCallback(async () => {
    const [e, p, t] = await Promise.all([
      raApi.getEnvironment().catch(() => null),
      raApi.getPolicy().catch(() => null),
      raApi.listTrust().catch(() => ({ records: [] })),
    ])
    if (e) setEnv(e)
    if (p) {
      setPolicy(p)
      setQuotasDraft(p.quotas)
    }
    setTrusts(t.records || [])
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  useLiveEvent((ev) => {
    if (ev.type === 'remote-access.changed') void load()
  })

  const savePolicy = async (next: AccessPolicy) => {
    setSavingPolicy(true)
    try {
      const saved = await raApi.savePolicy(next)
      setPolicy(saved)
      setQuotasDraft(saved.quotas)
      notify('已更新本机远程访问安全策略')
    } catch (e: any) {
      notify(e.message, true)
    } finally {
      setSavingPolicy(false)
    }
  }

  const addGrant = () => {
    if (!policy || !grantTarget.trim() || grantProtos.length === 0) return
    const nextGrants = [
      ...(policy.relay_grants || []).filter((g) => g.target_key !== grantTarget.trim()),
      { target_key: grantTarget.trim(), protocols: [...grantProtos] },
    ]
    void savePolicy({ ...policy, relay_grants: nextGrants })
    setGrantTarget('')
  }

  const removeGrant = (targetKey: string) => {
    if (!policy) return
    void savePolicy({ ...policy, relay_grants: (policy.relay_grants || []).filter((g) => g.target_key !== targetKey) })
  }

  const openNewGateway = () => {
    setEditingGwId(null)
    setGwName('本机 Docker guacd')
    setGwKind('docker')
    setGwAddr('127.0.0.1:4822')
    setGwHostId('')
    setGwContainer('dashbord-guacd')
    setGwManaged(true)
    setGwDrive(false)
    setGwIdleStop(0)
    setGwPin('')
    setGwOpen(true)
  }

  const openEditGateway = (gw: GatewayConfig) => {
    setEditingGwId(gw.id)
    setGwName(gw.name)
    setGwKind(gw.kind)
    setGwAddr(gw.addr)
    setGwHostId(gw.host_id || '')
    setGwContainer(gw.container_name || '')
    setGwManaged(gw.managed)
    setGwDrive(gw.allow_virtual_drive)
    setGwIdleStop(gw.idle_stop_minutes || 0)
    setGwPin(gw.tls_pin || '')
    setGwOpen(true)
  }

  const saveGateway = async () => {
    try {
      await raApi.saveGateway(editingGwId, {
        name: gwName.trim(),
        kind: gwKind,
        addr: gwAddr.trim(),
        host_id: gwHostId.trim(),
        managed: gwKind !== 'existing' && gwManaged,
        container_name: gwContainer.trim(),
        idle_stop_minutes: Math.max(0, Number(gwIdleStop) || 0),
        allow_virtual_drive: gwDrive,
        tls_pin: gwPin.trim(),
        enabled: true,
      })
      setGwOpen(false)
      setEditingGwId(null)
      notify(editingGwId ? '已更新 RDP 网关配置' : '已保存 RDP 网关配置')
      void load()
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  useEffect(() => {
    if (!activeTask || activeTask.status !== 'running') return
    const timer = window.setInterval(() => {
      raApi
        .getGatewayTask(activeTask.id)
        .then((st) => {
          setActiveTask(st)
          if (st.status !== 'running') {
            void load()
          }
        })
        .catch(() => {})
    }, 1000)
    return () => window.clearInterval(timer)
  }, [activeTask, load])

  const runGatewayAction = (gw: GatewayConfig, action: string, activeDesktops: number) => {
    const needConfirm = (action === 'stop' || action === 'uninstall') && activeDesktops > 0
    const exec = async (confirmActive: boolean) => {
      try {
        const res = await raApi.gatewayAction(gw.id, action, confirmActive)
        if (res.task_id) {
          const st = await raApi.getGatewayTask(res.task_id).catch(() => null)
          if (st) setActiveTask(st)
        }
        notify(`已提交网关任务：${action}`)
        setTimeout(() => void load(), 1500)
      } catch (e: any) {
        notify(e.message, true)
      }
    }
    if (needConfirm || action === 'install_docker' || action === 'install_local' || action === 'upgrade' || action === 'uninstall') {
      confirm({
        title: `确认执行网关动作 · ${action}`,
        description:
          needConfirm
            ? `当前存在 ${activeDesktops} 个活跃内嵌桌面会话，停止或卸载网关将立即断开这些桌面画面。`
            : `将在 ${gw.kind === 'remote' ? '远端受管主机' : '本机回环 127.0.0.1'} 执行 ${action} 操作（失败时自动回滚或仅清理本次资源）。`,
        confirmLabel: '确认执行',
        danger: action === 'uninstall' || action === 'stop',
        onConfirm: () => exec(true),
      })
    } else {
      void exec(false)
    }
  }

  return (
    <div className="space-y-4">
      {/* 环境与协议能力检测 */}
      <Card
        title="环境与协议能力"
        description="分开展示安装状态、运行状态与协议支持。缺少 guacd 网关仅影响浏览器内嵌 RDP，不影响 SSH、SFTP、内嵌 VNC 与原生桌面。"
        action={
          <button type="button" onClick={() => void load()} className="ui-btn h-7 text-xs">
            <RefreshCw className="h-3.5 w-3.5" /> 重新检测
          </button>
        }
      >
        {env ? (
          <div className="space-y-3 text-xs">
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
              {[
                { name: 'Tailscale', st: env.tailscale },
                { name: 'Docker', st: env.docker },
                { name: 'RDP 网关 (guacd)', st: env.guacd },
              ].map((item) => (
                <div key={item.name} className="rounded-lg border border-hairline-soft bg-surface p-2.5">
                  <div className="flex items-center justify-between">
                    <span className="font-medium text-ink">{item.name}</span>
                    <StatusDot tone={item.st.reachable ? 'ok' : item.st.installed ? 'warn' : 'neutral'} />
                  </div>
                  <div className="mt-1 text-[11px] text-muted">
                    {item.st.installed ? '已安装' : '未安装'} · {item.st.running ? '运行中' : '未运行'} ·{' '}
                    {item.st.reachable ? '可达' : '不可达'}
                  </div>
                  {item.st.message && <div className="mt-1 text-[11px] text-body">{item.st.message}</div>}
                </div>
              ))}
            </div>
            <div className="flex flex-wrap gap-2">
              {Object.entries(env.protocols || {}).map(([k, v]) => (
                <Pill key={k} tone={v.embedded_available ? 'ok' : 'neutral'}>
                  {k.toUpperCase()}: 内嵌{v.embedded_available ? '可用' : '需网关'} / 原生{v.native_available === 'available' ? '可用' : '未知'}
                </Pill>
              ))}
            </div>
            <div className="text-[11px] text-muted">
              当前并发占用：终端 {env.quotas.used_terminals}/{env.quotas.max_terminals} · 桌面 {env.quotas.used_desktops}/{env.quotas.max_desktops} · 传输{' '}
              {env.quotas.used_transfers}/{env.quotas.max_transfers}
            </div>
          </div>
        ) : (
          <div className="text-xs text-muted">加载环境状态中...</div>
        )}
      </Card>

      {/* RDP 网关管理 */}
      <Card
        title="RDP 网关 (guacd) 管理"
        description="guacd 本身不认证调用者：本机托管实例强制仅绑定 127.0.0.1 回环地址，远程网关强制经已验证 SSH 隧道接入。"
        action={
          <button type="button" onClick={openNewGateway} className="ui-btn ui-btn-primary h-7 text-xs">
            <Plus className="h-3.5 w-3.5" /> 添加网关
          </button>
        }
      >
        <div className="space-y-2 text-xs">
          {activeTask && (
            <div className="rounded-lg border border-hairline bg-surface p-2.5 space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <Pill tone={activeTask.status === 'success' ? 'ok' : activeTask.status === 'running' ? 'info' : 'warn'}>
                    {activeTask.status}
                  </Pill>
                  <span className="font-medium text-ink">
                    任务 {activeTask.action} · {activeTask.step}
                  </span>
                </div>
                {activeTask.status === 'running' ? (
                  <button
                    type="button"
                    onClick={() => void raApi.cancelGatewayTask(activeTask.id).then(() => notify('已发送取消请求'))}
                    className="ui-btn h-6 px-2 text-[11px] text-tone-error"
                  >
                    <XCircle className="h-3 w-3" /> 取消任务
                  </button>
                ) : (
                  <button type="button" onClick={() => setActiveTask(null)} className="text-[11px] text-muted hover:text-ink">
                    关闭
                  </button>
                )}
              </div>
              {activeTask.logs?.length > 0 && (
                <div className="max-h-24 overflow-y-auto rounded bg-canvas/70 px-2 py-1 font-mono text-[11px] text-muted">
                  {activeTask.logs.map((line, i) => (
                    <div key={i}>{line}</div>
                  ))}
                </div>
              )}
              {activeTask.error && <div className="text-[11px] text-tone-error">{activeTask.error}</div>}
            </div>
          )}
          {(env?.gateways || []).length === 0 ? (
            <div className="text-muted">暂未配置 guacd 网关。</div>
          ) : (
            env!.gateways.map((g) => (
              <div key={g.config.id} className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface px-3 py-2">
                <div>
                  <div className="flex flex-wrap items-center gap-2">
                    <StatusDot tone={g.reachable ? 'ok' : 'warn'} />
                    <span className="font-medium text-ink">{g.config.name}</span>
                    <Pill tone="neutral">{g.config.kind}</Pill>
                    {g.config.managed && <Pill tone="info">托管</Pill>}
                    {(g.version || g.config.version) && <Pill tone="ok">{g.version || g.config.version}</Pill>}
                  </div>
                  <div className="mt-0.5 font-mono text-[11px] text-muted">
                    {g.config.addr} · {g.message}
                    {g.config.managed && g.config.idle_stop_minutes > 0 ? ` · 空闲 ${g.config.idle_stop_minutes} 分钟自动停止` : ''}
                  </div>
                  {g.capabilities && <div className="mt-0.5 text-[11px] text-muted">{g.capabilities}</div>}
                </div>
                <div className="flex flex-wrap items-center gap-1">
                  <button type="button" onClick={() => openEditGateway(g.config)} className="ui-icon-btn h-6 w-6" title="编辑网关配置">
                    <Pencil className="h-3.5 w-3.5" />
                  </button>
                  <button type="button" onClick={() => runGatewayAction(g.config, 'check', g.active_desktops)} className="ui-btn h-6 px-2 text-[11px]">
                    检测
                  </button>
                  {g.config.managed && g.config.kind !== 'existing' && (
                    <>
                      <button
                        type="button"
                        onClick={() => runGatewayAction(g.config, g.config.kind === 'local' ? 'install_local' : 'install_docker', g.active_desktops)}
                        className="ui-btn h-6 px-2 text-[11px]"
                      >
                        <Wrench className="h-3 w-3" /> {g.config.kind === 'local' ? '本机安装' : '安装容器'}
                      </button>
                      <button type="button" onClick={() => runGatewayAction(g.config, 'start', g.active_desktops)} className="ui-btn h-6 px-2 text-[11px]">
                        <Play className="h-3 w-3" /> 启动
                      </button>
                      <button type="button" onClick={() => runGatewayAction(g.config, 'stop', g.active_desktops)} className="ui-btn h-6 px-2 text-[11px]">
                        <Square className="h-3 w-3" /> 停止
                      </button>
                      {g.config.kind === 'local' ? (
                        <span className="text-muted">升级和卸载请使用系统包管理器</span>
                      ) : <>
                      <button type="button" onClick={() => runGatewayAction(g.config, 'upgrade', g.active_desktops)} className="ui-btn h-6 px-2 text-[11px]">
                        <ArrowUpCircle className="h-3 w-3" /> 升级
                      </button>
                      <button type="button" onClick={() => runGatewayAction(g.config, 'uninstall', g.active_desktops)} className="ui-btn h-6 px-2 text-[11px] text-tone-error">
                        卸载
                      </button>
                      </>}
                    </>
                  )}
                  <button
                    type="button"
                    onClick={() => void raApi.deleteGateway(g.config.id).then(() => load())}
                    className="ui-icon-btn h-6 w-6 hover:!text-tone-error"
                    title="移除记录"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            ))
          )}
        </div>
      </Card>

      {/* 本机安全策略 */}
      {policy && (
        <Card
          title="本机安全与中转策略（仅本机生效 · 不同步）"
          description="服务器中转、保存凭据、自动同步剪贴板与麦克风默认关闭；文件传输与声音输出默认允许。修改后立即对活动连接生效。"
        >
          <div className="space-y-3 text-xs">
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
              {[
                { key: 'relay_enabled', label: '允许本机作为服务器中转（默认关闭）' },
                { key: 'allow_save_credentials', label: '允许加密保存远程登录凭据（默认关闭）' },
                { key: 'allow_auto_clipboard', label: '允许桌面自动双向同步剪贴板（默认关闭）' },
                { key: 'allow_file_transfer', label: '允许 SFTP 与虚拟盘文件传输（默认开启）' },
                { key: 'allow_audio_output', label: '允许 RDP 声音输出（默认开启）' },
                { key: 'allow_microphone', label: '允许麦克风重定向（默认关闭）' },
              ].map((item) => (
                <label key={item.key} className="flex cursor-pointer items-center gap-2 rounded-lg border border-hairline-soft bg-surface px-3 py-2">
                  <input
                    type="checkbox"
                    disabled={savingPolicy}
                    checked={Boolean((policy as any)[item.key])}
                    onChange={(e) => void savePolicy({ ...policy, [item.key]: e.target.checked })}
                  />
                  <span>{item.label}</span>
                </label>
              ))}
            </div>

            {/* 服务器中转目标与协议白名单 */}
            {policy.relay_enabled && (
              <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3">
                <div className="font-medium text-ink flex items-center gap-1.5">
                  <Shield className="h-3.5 w-3.5 text-primary" /> 服务器中转显式授权白名单
                </div>
                <div className="text-[11px] text-muted">仅列出明确授权的节点 ID 或子网 IP 及允许协议；未列出的目标默认拒绝。</div>
                <div className="flex flex-wrap items-center gap-2">
                  <input
                    value={grantTarget}
                    onChange={(e) => setGrantTarget(e.target.value)}
                    placeholder="目标节点 ID 或子网 IP"
                    className="ui-input-sm w-48 font-mono"
                  />
                  {['ssh', 'tailscale_ssh', 'sftp', 'rdp', 'vnc'].map((p) => (
                    <label key={p} className="inline-flex cursor-pointer items-center gap-1">
                      <input
                        type="checkbox"
                        checked={grantProtos.includes(p)}
                        onChange={(e) =>
                          setGrantProtos((cur) => (e.target.checked ? [...cur, p] : cur.filter((x) => x !== p)))
                        }
                      />
                      <span className="uppercase">{p}</span>
                    </label>
                  ))}
                  <button type="button" onClick={addGrant} className="ui-btn ui-btn-primary h-6 px-2 text-[11px]">
                    添加授权
                  </button>
                </div>
                <div className="divide-y divide-hairline-soft">
                  {(policy.relay_grants || []).map((g) => (
                    <div key={g.target_key} className="flex items-center justify-between py-1.5">
                      <span className="font-mono text-ink">{g.target_key}</span>
                      <div className="flex items-center gap-2">
                        <span className="font-mono text-[11px] text-muted">{g.protocols.join(', ')}</span>
                        <button type="button" onClick={() => removeGrant(g.target_key)} className="text-tone-error hover:underline">
                          撤销
                        </button>
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            )}

            {/* 高级会话配额与超时策略（仅本机） */}
            {quotasDraft && (
              <details className="rounded-lg border border-hairline-soft bg-surface p-3">
                <summary className="cursor-pointer select-none font-medium text-ink">
                  高级配额与保活超时（仅本机）
                </summary>
                <div className="mt-3 grid grid-cols-2 gap-2.5 sm:grid-cols-4">
                  {[
                    { key: 'max_terminals', label: '终端并发上限', min: 1, max: 64 },
                    { key: 'max_desktops', label: '桌面并发上限', min: 1, max: 16 },
                    { key: 'max_transfers', label: '并发传输上限', min: 1, max: 16 },
                    { key: 'terminal_scrollback_lines', label: '终端缓冲行数', min: 500, max: 50000 },
                    { key: 'terminal_detach_minutes', label: '终端断线保留(分)', min: 1, max: 240 },
                    { key: 'desktop_detach_seconds', label: '桌面断线保留(秒)', min: 10, max: 600 },
                    { key: 'probe_cache_seconds', label: '探测缓存(秒)', min: 10, max: 600 },
                    { key: 'history_retention_days', label: '记录保留(天)', min: 1, max: 365 },
                  ].map((f) => (
                    <div key={f.key}>
                      <label className="mb-1 block text-[11px] text-muted">{f.label}</label>
                      <input
                        type="number"
                        min={f.min}
                        max={f.max}
                        value={(quotasDraft as any)[f.key] ?? 0}
                        onChange={(e) =>
                          setQuotasDraft({
                            ...quotasDraft,
                            [f.key]: Math.max(f.min, Math.min(f.max, Number(e.target.value) || f.min)),
                          })
                        }
                        className="ui-input-sm w-full font-mono"
                      />
                    </div>
                  ))}
                </div>
                <div className="mt-3 flex justify-end">
                  <button
                    type="button"
                    disabled={savingPolicy}
                    onClick={() => void savePolicy({ ...policy, quotas: quotasDraft })}
                    className="ui-btn ui-btn-primary h-7 text-xs"
                  >
                    保存配额设置
                  </button>
                </div>
              </details>
            )}
          </div>
        </Card>
      )}

      {/* 本机已核验指纹列表 */}
      <Card
        title="可信主机与证书指纹（仅本机）"
        description="首次连接后记录主机公钥指纹；当目标重装系统导致指纹变更时，可在此核实并重置。"
      >
        {trusts.length === 0 ? (
          <div className="text-xs text-muted">暂无已记录的主机指纹。</div>
        ) : (
          <div className="divide-y divide-hairline-soft text-xs">
            {trusts.map((t) => (
              <div key={t.id} className="flex items-center justify-between gap-2 py-2">
                <div className="min-w-0">
                  <div className="flex items-center gap-1.5">
                    <ShieldCheck className="h-3.5 w-3.5 text-tone-ok" />
                    <span className="font-mono font-medium text-ink">
                      {t.protocol.toUpperCase()} · {t.endpoint}
                    </span>
                  </div>
                  <div className="truncate font-mono text-[11px] text-muted">{t.fingerprint || '(仅本机私钥覆盖)'}</div>
                </div>
                <button
                  type="button"
                  onClick={() => void raApi.deleteTrust(t.id).then(() => load())}
                  className="ui-btn h-6 px-2 text-[11px] text-tone-error"
                >
                  重置信任
                </button>
              </div>
            ))}
          </div>
        )}
      </Card>

      {/* 添加 RDP 网关弹窗 */}
      <Dialog
        open={gwOpen}
        title="添加 RDP 网关 (guacd)"
        description="优先接入已有网关或本机 Docker 隔离容器；远程主机网关经 SSH 隧道访问，须知该主机可接触凭据与画面。"
        onClose={() => setGwOpen(false)}
        footer={
          <>
            <button type="button" onClick={() => setGwOpen(false)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" onClick={() => void saveGateway()} className="ui-btn ui-btn-primary">
              保存网关
            </button>
          </>
        }
      >
        <div className="space-y-3 text-xs">
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-muted">名称</label>
              <input value={gwName} onChange={(e) => setGwName(e.target.value)} className="ui-input w-full" />
            </div>
            <div>
              <label className="mb-1 block text-muted">部署类型</label>
              <select value={gwKind} onChange={(e) => setGwKind(e.target.value as GatewayConfig['kind'])} className="ui-input w-full">
                <option value="docker">本机 Docker 容器（推荐）</option>
                <option value="existing">已有本机 guacd</option>
                <option value="local">本机原生服务</option>
                <option value="remote">受管远端主机（经 SSH 隧道）</option>
              </select>
            </div>
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-muted">监听地址（推荐 127.0.0.1:4822）</label>
              <input value={gwAddr} onChange={(e) => setGwAddr(e.target.value)} className="ui-input w-full font-mono" />
            </div>
            <div>
              <label className="mb-1 block text-muted">容器名（Docker 模式）</label>
              <input value={gwContainer} onChange={(e) => setGwContainer(e.target.value)} className="ui-input w-full font-mono" />
            </div>
          </div>
          {gwKind === 'remote' && (
            <div>
              <label className="mb-1 block text-muted">远端 SSH 主机 ID（部署模块机器 ID）</label>
              <input value={gwHostId} onChange={(e) => setGwHostId(e.target.value)} className="ui-input w-full font-mono" />
            </div>
          )}
          <div className="grid grid-cols-2 gap-2">
            <div>
              <label className="mb-1 block text-muted">RDP 证书指纹固定（可选）</label>
              <input value={gwPin} onChange={(e) => setGwPin(e.target.value)} placeholder="SHA256 指纹，留空则按网关策略" className="ui-input w-full font-mono" />
            </div>
            <div>
              <label className="mb-1 block text-muted">空闲自动停止（分钟，0 为不自动停）</label>
              <input
                type="number"
                min={0}
                max={1440}
                value={gwIdleStop}
                onChange={(e) => setGwIdleStop(Math.max(0, Number(e.target.value) || 0))}
                className="ui-input w-full font-mono"
              />
            </div>
          </div>
          <div className="flex flex-wrap gap-4">
            <label className="inline-flex cursor-pointer items-center gap-1.5">
              <input type="checkbox" disabled={gwKind === 'existing'} checked={gwKind !== 'existing' && gwManaged} onChange={(e) => setGwManaged(e.target.checked)} />
              <span>{gwKind === 'local' ? '仅托管本工具启动的进程' : gwKind === 'existing' ? '已有网关仅检测可用性' : '由 Dashbord 托管容器启停与升级'}</span>
            </label>
            <label className="inline-flex cursor-pointer items-center gap-1.5">
              <input type="checkbox" checked={gwDrive} onChange={(e) => setGwDrive(e.target.checked)} />
              <span>允许按会话隔离的 RDP 虚拟盘</span>
            </label>
          </div>
          {gwKind === 'remote' && (
            <Notice tone="warn">安全提示：远程 guacd 所在主机在转发期间会接触目标 RDP 凭据和画面，请仅在可信主机启用。</Notice>
          )}
        </div>
      </Dialog>
    </div>
  )
}

export { CheckCircle2 }
