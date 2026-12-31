/** 部署概览页展示机器与实例状态，并支持直接拉起、重启和发版。 */
import { useState } from 'react'
import type { InspectionView, inspectionViews } from '../inspection'
import { Clock, FolderGit2, Plus } from 'lucide-react'
import { useShell } from '../runtime'
import { openDeployHost, useLive } from '../runtime'
import { AlertsBar } from '../runtime'
import { useModuleLabel } from '../runtime'
import {
  Activity,
  AlertTriangle,
  ExternalLink,
  Globe,
  Loader2,
  Play,
  RefreshCw,
  Rocket,
  RotateCw,
  ScrollText,
  Search,
  Server,
  Terminal,
  Wrench,
  Zap,
} from 'lucide-react'
import { api, getCaddyLiveUrl } from '../runtime'
import type { Deployment, Host, OverviewData } from '../runtime'
import { EmptyState, MeterStat, Notice, Page, PageHeader, Pill, RowMenu, SearchField, Segmented, StatGrid, StatTile, StatusDot, Tag, Toolbar } from '../runtime'

interface Props {
  data: OverviewData | null
  inspection: ReturnType<typeof inspectionViews>
  onRefresh: () => void
  onOpenQuickDeploy: () => void
  onOpenTerminal: (h: Host) => void
  onOpenInit: (h: Host) => void
  onOpenDeploy: (d: Deployment, autoStart?: boolean) => void
  onOpenLogs: (d: Deployment) => void
  onOpenCaddy: (d: Deployment) => void
  onNotify: (msg: string, isError?: boolean) => void
  onOpenHost: (hostId: string) => void
  onOpenHostInstances: (h: Host) => void
  onOpenProject: (projectId: string) => void
  /** 无参数和返回值，由宿主打开全部项目，导航异常交给宿主处理。 */
  onOpenProjects: () => void
  onOpenPage: (tab: 'deployments' | 'hosts') => void
}

type ModuleSummaries = {
  summaries: { module_id: string; metrics: { key: string; value: unknown; [key: string]: unknown }[]; [key: string]: any }[]
}

/**
 * 展示部署概览。参数 Props 包含当前巡检结果及宿主导航回调，返回 JSX.Element。
 * 读取失败由宿主提示。项目失联时仍显示实例和状态，不能从不存在的项目推断操作目标。
 */
export function OverviewPage({
  data,
  inspection,
  onRefresh,
  onOpenTerminal,
  onOpenInit,
  onOpenDeploy,
  onOpenLogs,
  onOpenCaddy,
  onNotify,
  onOpenHost,
  onOpenHostInstances,
  onOpenProject,
  onOpenProjects,
  onOpenPage,
}: Props) {
  const { authStatus, refreshAuth } = useShell()
  const { summary } = useLive() as { summary: ModuleSummaries | null }
  const label = useModuleLabel()
  const summaries = (summary?.summaries || []).filter((x) => ['projects', 'deploy', 'local'].includes(x.module_id))
  const projMetric = (key: string) => Number(summary?.summaries.find((x) => x.module_id === 'projects')?.metrics.find((m) => m.key === key)?.value || 0)
  const [inspecting, setInspecting] = useState(false)
  const [savingAutoInspect, setSavingAutoInspect] = useState(false)
  const updateAutoInspect = async (minutes: number) => {
    setSavingAutoInspect(true)
    try {
      await api('/api/settings/panel', {
        method: 'PUT',
        body: JSON.stringify({ auto_inspect_minutes: minutes }),
      })
      refreshAuth()
      onNotify(minutes > 0 ? `已开启后台定时巡检：每 ${minutes} 分钟一次` : '已关闭后台定时自动巡检')
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setSavingAutoInspect(false)
    }
  }
  const [busyDepId, setBusyDepId] = useState<string | null>(null)
  const controlDep = async (d: Deployment, action: 'start' | 'stop' | 'restart') => {
    const label = { start: '启动', stop: '停止', restart: '重启' }[action]
    setBusyDepId(d.id)
    try {
      await api(`/api/deployments/${encodeURIComponent(d.id)}/control`, {
        method: 'POST',
        body: JSON.stringify({ action }),
      })
      onNotify(`${d.project_name} @ ${d.host_name} 已执行${label}`)
      onRefresh()
    } catch (e: any) {
      onNotify(e?.message || `执行${label}失败`, true)
    } finally {
      setBusyDepId(null)
    }
  }
  const [search, setSearch] = useState('')
  const [onlyAbnormal, setOnlyAbnormal] = useState(false)

  const inspectAll = async () => {
    setInspecting(true)
    try {
      await api('/api/inspect-all', { method: 'POST' })
      onNotify('已完成全部机器与服务状态巡检')
      onRefresh()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setInspecting(false)
    }
  }

  const ackReboot = async (hostId: string) => {
    await api(`/api/hosts/${hostId}/ack-reboot`, { method: 'POST' })
    onRefresh()
  }

  const hosts = data?.hosts || []
  const deployments = data?.deployments || []
  const depsByHost = new Map<string, Deployment[]>()
  for (const d of deployments) {
    depsByHost.set(d.host_id, [...(depsByHost.get(d.host_id) || []), d])
  }

  // 顶部计数、列表筛选和实例行都使用项目页同一轮的有效证据。没有返回摘要时不回退到上次保存的运行状态。
  const { counts, views, hostStatus } = inspection
  const pending = counts.unknown + Math.max(0, deployments.length - views.size)
  const rebooted = data?.rebooted_hosts || 0
  const abnormal = new Set(hosts.filter(h =>
    hostStatus.get(h.id) === 'offline' || h.rebooted_recently || h.jump_unavailable ||
    depsByHost.get(h.id)?.some(d => views.get(d.id)?.problem),
  ).map(h => h.id))
  const q = search.trim().toLowerCase()
  const filteredHosts = hosts.filter((h) => {
    const hDeps = depsByHost.get(h.id) || []
    if (onlyAbnormal && !abnormal.has(h.id)) return false
    if (!q) return true
    if (
      h.name.toLowerCase().includes(q) ||
      h.host.toLowerCase().includes(q) ||
      h.group_name.toLowerCase().includes(q)
    ) {
      return true
    }
    return hDeps.some(
      (d) =>
        (d.project_name || '').toLowerCase().includes(q) ||
        (d.instance_name || '').toLowerCase().includes(q) ||
        (d.caddy_config?.listen_addr || '').toLowerCase().includes(q),
    )
  })

  return (
    <Page>
      <PageHeader
        title="部署概览"
        description="巡检机器和服务状态，确认异常原因后可单独启动实例。"
        actions={
          <>
            <label
              className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-hairline bg-surface px-2.5 text-[12px] text-muted"
              title="后台静默定时检测机器重启、CPU/内存/磁盘与服务存活状态"
            >
              <Clock className="h-3.5 w-3.5 shrink-0 text-tone-info" />
              <select
                aria-label="后台定时自动巡检"
                disabled={savingAutoInspect}
                value={authStatus?.auto_inspect_minutes ?? 0}
                onChange={(e) => updateAutoInspect(Number(e.target.value) || 0)}
                className="bg-transparent text-[12.5px] font-medium text-ink outline-none"
              >
                <option value={0}>自动巡检：关</option>
                <option value={2}>每 2 分钟巡检</option>
                <option value={3}>每 3 分钟巡检</option>
                <option value={4}>每 4 分钟巡检</option>
                <option value={5}>每 5 分钟巡检</option>
                <option value={10}>每 10 分钟巡检（5m 有效）</option>
                <option value={30}>每 30 分钟巡检（5m 有效）</option>
              </select>
            </label>
            <button disabled={inspecting} onClick={inspectAll} className="ui-btn ui-btn-lg">
              {inspecting ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />}
              全量巡检
            </button>
          </>
        }
      />

      <StatGrid>
        <StatTile
            onClick={onOpenProjects}
            label="项目"
            icon={FolderGit2}
            value={projMetric('total')}
            hint={projMetric('dirty') + projMetric('ahead') > 0 ? `${projMetric('dirty')} 个未提交 · ${projMetric('ahead')} 个待推送` : '代码都已提交并推送'}
            tone={projMetric('dirty') + projMetric('ahead') > 0 ? 'warn' : 'neutral'}
          />
        <StatTile
          onClick={() => onOpenPage('hosts')}
          label="在线机器"
          icon={Server}
          value={counts.online}
          unit={`/ ${data?.hosts_count ?? 0}`}
          hint={
            (data?.hosts_count ?? 0) === 0
              ? '尚未添加机器'
              : rebooted > 0
              ? `${rebooted} 台近期重启`
              : counts.online === (data?.hosts_count ?? 0)
              ? '全部在线'
              : `${(data?.hosts_count ?? 0) - counts.online} 台离线或未检测`
          }
          meter={data?.hosts_count ? (counts.online / data.hosts_count) * 100 : 0}
        />
        <StatTile onClick={() => onOpenPage('deployments')} label="运行中实例" icon={Activity} value={counts.running} unit={`/ ${deployments.length}`} hint={`共 ${deployments.length} 个部署实例`} />
        <StatTile
          label="停止或异常"
          icon={AlertTriangle}
          value={counts.problems}
          tone={counts.problems > 0 ? 'error' : 'neutral'}
          hint={pending ? `${pending} 个实例待核实` : counts.problems ? '请核对异常实例' : deployments.length ? '当前巡检未发现异常' : '尚无部署实例'}
        />
      </StatGrid>

      <AlertsBar summaries={summaries} label={label} />

      <h2 className="pt-2 text-[15px] font-semibold text-ink">机器与实例</h2>

      {(depsByHost.get('__local__')?.length || 0) > 0 && (() => {
        const localDeps = depsByHost.get('__local__') || []
        return (
          <section className="ui-card flex flex-col overflow-hidden">
            <div className="flex flex-wrap items-center justify-between gap-3 px-5 py-4">
              <div className="flex flex-wrap items-center gap-2">
                <StatusDot tone="ok" live />
                <button
                  type="button"
                  className="text-[15px] font-semibold text-ink hover:text-primary hover:underline"
                  onClick={() => onOpenHost('__local__')}
                  title="在「项目 · 本机」中查看"
                >
                  {localDeps[0]?.host_name || '本机'}
                </button>
                <Tag>本机直连 · 免 SSH</Tag>
                <span className="font-mono text-[12px] text-muted">127.0.0.1</span>
              </div>
              <div className="flex items-center gap-1.5">
                <button type="button" onClick={() => onOpenHost('__local__')} className="ui-btn h-7 px-2.5 text-[12px]">
                  前往本机服务
                </button>
              </div>
            </div>
            <div className="border-t border-hairline-soft">
              <ul className="divide-y divide-hairline-soft">
                {localDeps.map((d) => {
                  const view = views.get(d.id)
                  const liveUrl = getCaddyLiveUrl(d)
                  return (
                    <li key={d.id} className="group flex items-center justify-between gap-3 px-5 py-3 transition-colors hover:bg-surface/70">
                      <div className="min-w-0 flex-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <InspectionBadges view={view} />
                          <button
                            type="button"
                            className="truncate text-[13px] font-medium text-ink hover:text-primary hover:underline"
                            disabled={!d.project_slug}
                            onClick={() => onOpenProject(d.project_id)}
                            title={d.project_slug ? '打开项目的部署页' : '项目不可用，已保留实例记录'}
                          >
                            {d.project_name}
                          </button>
                          {d.instance_name && <Tag mono>{d.instance_name}</Tag>}
                          <Tag mono={d.process_mode !== 'process'}>{d.process_mode === 'process' ? '本机进程' : d.process_mode}</Tag>
                          {d.current_release && <span className="font-mono text-[11px] text-muted-soft">{view?.pointer === 'matched' ? '当前指向' : '记录版本'} {d.current_release}</span>}
                          {liveUrl && (
                            <a
                              href={liveUrl}
                              target="_blank"
                              rel="noreferrer"
                              className="inline-flex items-center gap-0.5 font-mono text-[11px] text-primary hover:underline"
                              title={`新标签页打开 ${liveUrl}`}
                            >
                              {d.caddy_config?.listen_addr}
                              <ExternalLink className="h-2.5 w-2.5" />
                            </a>
                          )}
                        </div>
                        {view && view.status !== 'unknown' && d.last_status_msg && (
                          <div className="mt-1 truncate text-[12px] text-muted" title={d.last_status_msg}>
                            {d.last_status_msg}
                          </div>
                        )}
                      </div>
                      <div className="flex shrink-0 items-center gap-1">
                        {!d.project_slug ? (
                          <Tag>仅查看 · 请核实项目关联</Tag>
                        ) : (
                          <>
                            {(view?.status === 'stopped' || view?.status === 'failed') && d.process_mode !== 'static' && (
                              <button disabled={busyDepId === d.id} onClick={() => controlDep(d, 'start')} className="ui-btn min-h-11 sm:min-h-7 px-2.5 text-[12px]">
                                <Play className="h-3 w-3" /> 拉起
                              </button>
                            )}
                            {d.process_mode !== 'legacy' && (
                              <button onClick={() => onOpenDeploy(d, true)} className="ui-btn h-7 px-2.5 text-[12px]">
                                <Zap className="h-3 w-3" /> 发版
                              </button>
                            )}
                            <button onClick={() => onOpenLogs(d)} className="ui-icon-btn h-7 w-7" title="实时日志" aria-label="实时日志">
                              <ScrollText className="h-3.5 w-3.5" />
                            </button>
                          </>
                        )}
                      </div>
                    </li>
                  )
                })}
              </ul>
            </div>
          </section>
        )
      })()}

      {hosts.length === 0 ? (
        (depsByHost.get('__local__')?.length || 0) === 0 && (
          <EmptyState
            icon={Server}
            title="还没有添加远程机器"
            description="支持在项目的「部署」或「快速部署」中免 SSH 直接部署到本机；若需部署到远程 Linux 服务器或 Mac，可在此添加机器。"
            action={
              <button type="button" onClick={() => openDeployHost({ kind: 'create', input: {} })} className="ui-btn ui-btn-primary">
                <Plus className="h-4 w-4" /> 添加远程机器
              </button>
            }
          />
        )
      ) : (
        <>
          <Toolbar
            end={
              <Segmented
                value={onlyAbnormal ? 'abnormal' : 'all'}
                onChange={(v) => setOnlyAbnormal(v === 'abnormal')}
                options={[
                  { value: 'all', label: '全部', count: hosts.length },
                  { value: 'abnormal', label: '需关注', count: abnormal.size },
                ]}
              />
            }
          >
            <SearchField value={search} onChange={setSearch} placeholder="搜索机器、IP、分组、服务或域名" className="w-80" />
          </Toolbar>

          {filteredHosts.length === 0 ? (
            <EmptyState
              icon={Search}
              title="没有匹配的机器或服务"
              description="换个关键词再试。"
              action={
                <button type="button" onClick={() => setSearch('')} className="ui-btn">
                  清除搜索
                </button>
              }
            />
          ) : (
            <div className="grid grid-cols-1 gap-4 2xl:grid-cols-2">
              {filteredHosts.map((h) => {
                const hostDeps = depsByHost.get(h.id) || []
                const state = hostStatus.get(h.id)
                const isOnline = state === 'online'
                const tone = isOnline ? 'ok' : state === 'offline' ? 'error' : 'neutral'
                return (
                  <section key={h.id} className="ui-card flex flex-col overflow-hidden">
                    <div className="p-5">
                      <div className="flex items-start justify-between gap-3">
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <StatusDot tone={tone} live={isOnline} />
                            <button type="button" className="truncate text-[15px] font-semibold text-ink hover:text-primary hover:underline" onClick={() => onOpenHost(h.id)} title="在「机器」中查看">
                              {h.name}
                            </button>
                            <Tag>{h.group_name}</Tag>
                            {h.jump_unavailable ? <Pill tone="warn">跳板不可用</Pill> : !isOnline && <Tag>{state === 'offline' ? '离线' : '状态未知'}</Tag>}
                            <Tag mono>{h.arch || 'amd64'}</Tag>
                            {h.jump_host_id && <Tag>经跳板 {h.jump_host_name || ''}</Tag>}
                            {h.rebooted_recently && (
                              <button onClick={() => ackReboot(h.id)} title="确认已处理重启提醒">
                                <Pill tone="warn" dot>
                                  近期重启 · 消警
                                </Pill>
                              </button>
                            )}
                          </div>
                          <div className="mt-1.5 flex flex-wrap items-center gap-x-2 font-mono text-[12px] text-muted">
                            <span>
                              {h.username}@{h.host}:{h.port}
                            </span>
                            {h.os_info && <span className="font-sans text-muted-soft">· {h.os_info}</span>}
                            {isOnline && h.uptime_text && <span className="font-sans text-muted-soft">· {h.uptime_text}</span>}
                          </div>
                        </div>
                        <div className="flex shrink-0 items-center gap-1">
                          <button onClick={() => onOpenTerminal(h)} className="ui-icon-btn" title="Web 终端" aria-label="Web 终端">
                            <Terminal className="h-4 w-4" />
                          </button>
                          <RowMenu items={[{ label: '新机环境初始化', icon: Wrench, onClick: () => onOpenInit(h) }]} />
                        </div>
                      </div>

                      <div className="mt-5 grid grid-cols-3 gap-5">
                        <MeterStat label="CPU" value={h.cpu_usage} probed={isOnline} />
                        <MeterStat label="内存" value={h.mem_usage} probed={isOnline} />
                        <MeterStat label="磁盘 /" value={h.disk_usage} probed={isOnline} />
                      </div>
                      <div className="mt-4 flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px]">
                        <span className="text-muted-soft">已装工具</span>
                        {(['caddy', 'node', 'python', 'uv', 'docker', 'rsync'] as const).map((k) => (
                          <span key={k} className={`inline-flex items-center gap-1 font-mono ${h.installed_tools?.[k] ? 'text-body' : 'text-muted-soft'}`}>
                            {h.installed_tools?.[k] && <span className="h-1 w-1 rounded-full bg-tone-ok" />}
                            {k}
                          </span>
                        ))}
                      </div>
                    </div>

                    <div className="flex-1 border-t border-hairline-soft">
                      <div className="flex items-center justify-between bg-surface px-5 py-2 text-[12px] text-muted">
                        <span>部署实例</span>
                        <button
                          type="button"
                          disabled={hostDeps.length === 0}
                          className="font-mono tabular-nums enabled:hover:text-primary enabled:hover:underline"
                          onClick={() => onOpenHostInstances(h)}
                          title="在「部署实例」中查看这台机器的实例"
                        >
                          {hostDeps.length}
                        </button>
                      </div>
                      {hostDeps.length === 0 ? (
                        <div className="px-5 py-4 text-[13px] text-muted-soft">暂未关联部署实例</div>
                      ) : (
                        <ul className="divide-y divide-hairline-soft">
                          {hostDeps.map((d) => {
                            const view = views.get(d.id)
                            const liveUrl = getCaddyLiveUrl(d)
                            return (
                              <li key={d.id} className="group flex items-center justify-between gap-3 px-5 py-3 transition-colors hover:bg-surface/70">
                                <div className="min-w-0 flex-1">
                                  <div className="flex flex-wrap items-center gap-2">
                                    <InspectionBadges view={view} />
                                    <button
                                      type="button"
                                      className="truncate text-[13px] font-medium text-ink hover:text-primary hover:underline"
                                      disabled={!d.project_slug}
                                      onClick={() => onOpenProject(d.project_id)}
                                      title={d.project_slug ? '打开项目的部署页' : '项目不可用，已保留实例记录'}
                                    >
                                      {d.project_name}
                                    </button>
                                    {d.instance_name && <Tag mono>{d.instance_name}</Tag>}
                                    <Tag mono>{d.process_mode}</Tag>
                                    {d.current_release && <span className="font-mono text-[11px] text-muted-soft">{view?.pointer === 'matched' ? '当前指向' : '记录版本'} {d.current_release}</span>}
                                    {liveUrl && (
                                      <a
                                        href={liveUrl}
                                        target="_blank"
                                        rel="noreferrer"
                                        className="inline-flex items-center gap-0.5 font-mono text-[11px] text-primary hover:underline"
                                        title={`新标签页打开 ${liveUrl}`}
                                      >
                                        {d.caddy_config?.listen_addr}
                                        <ExternalLink className="h-2.5 w-2.5" />
                                      </a>
                                    )}
                                  </div>
                                  {view && view.status !== 'unknown' && d.last_status_msg && (
                                    <div className="mt-1 truncate text-[12px] text-muted" title={d.last_status_msg}>
                                      {d.last_status_msg}
                                    </div>
                                  )}
                                </div>
                                <div className="flex shrink-0 items-center gap-1">
                                  {!d.project_slug ? (
                                    <Tag>仅查看 · 请核实项目关联</Tag>
                                  ) : (
                                    <>
                                      {(view?.status === 'stopped' || view?.status === 'failed') && d.process_mode !== 'static' && (
                                        <button disabled={busyDepId === d.id} onClick={() => controlDep(d, 'start')} className="ui-btn min-h-11 sm:min-h-7 px-2.5 text-[12px]">
                                          <Play className="h-3 w-3" /> 拉起
                                        </button>
                                      )}
                                      {d.process_mode !== 'legacy' && (
                                        <button
                                          onClick={() => onOpenDeploy(d, true)}
                                          className="ui-btn h-7 px-2.5 text-[12px]"
                                          title="一键构建并部署"
                                        >
                                          <Zap className="h-3 w-3" /> 发版
                                        </button>
                                      )}
                                      <button onClick={() => onOpenLogs(d)} className="ui-icon-btn h-7 w-7" title="实时日志" aria-label="实时日志">
                                        <ScrollText className="h-3.5 w-3.5" />
                                      </button>
                                      <RowMenu
                                        size="sm"
                                        items={[
                                          { label: '部署控制台', icon: Rocket, onClick: () => onOpenDeploy(d, false) },
                                          { label: d.caddy_enabled ? 'Caddy 配置（已启用）' : 'Caddy 配置', icon: Globe, onClick: () => onOpenCaddy(d) },
                                          {
                                            label: '重启服务',
                                            icon: RotateCw,
                                            hidden: d.process_mode === 'static',
                                            disabled: busyDepId === d.id,
                                            onClick: () => controlDep(d, 'restart'),
                                            separator: true,
                                          },
                                        ]}
                                      />
                                    </>
                                  )}
                                </div>
                              </li>
                            )
                          })}
                        </ul>
                      )}
                    </div>
                  </section>
                )
              })}
            </div>
          )}
        </>
      )}
    </Page>
  )
}

/** 接收 view（可选实例巡检摘要），返回进程与入口的独立标签。证据缺失只提示待核实，无异常。 */
export function InspectionBadges({ view }: { view?: InspectionView }) {
  return <>
    <StatusBadge status={view?.status || 'unknown'} />
    {view?.pointer === 'drift' && <Pill tone="warn">版本指向不符</Pill>}
    {view?.check === '未通过' && <Pill tone="warn">探活未通过</Pill>}
    {view?.check === '配置无效' && <Pill tone="warn">探活配置无效</Pill>}
    {view?.check === '未知' && <Tag>探活未知</Tag>}
    {view?.problem && view.reach !== '可达' && view.reach !== '可达性未知' && <Pill tone="warn">{view.reach}</Pill>}
  </>
}

/** 接收 status（实例运行状态字符串），返回对应标签。缺失或无法识别的状态均显示未知，无异常。 */
export function StatusBadge({ status }: { status: string }) {
  if (status === 'running') return <Pill tone="ok" dot>运行中</Pill>
  if (status === 'stopped') return <Pill tone="error" dot>已停止</Pill>
  if (status === 'failed') return <Pill tone="error" dot>异常</Pill>
  return <Pill dot>运行未知</Pill>
}
