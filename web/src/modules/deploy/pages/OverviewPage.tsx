import { useMemo, useState } from 'react'
import {
  Activity,
  AlertTriangle,
  CheckCircle2,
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
import { api, getCaddyLiveUrl } from '../../../api'
import type { Deployment, Host, OverviewData } from '../../../types'

interface Props {
  data: OverviewData | null
  onRefresh: () => void
  onOpenQuickDeploy: () => void
  onOpenTerminal: (h: Host) => void
  onOpenInit: (h: Host) => void
  onOpenDeploy: (d: Deployment, autoStart?: boolean) => void
  onOpenLogs: (d: Deployment) => void
  onOpenCaddy: (d: Deployment) => void
  onNotify: (msg: string, isError?: boolean) => void
}

export function OverviewPage({
  data,
  onRefresh,
  onOpenQuickDeploy,
  onOpenTerminal,
  onOpenInit,
  onOpenDeploy,
  onOpenLogs,
  onOpenCaddy,
  onNotify,
}: Props) {
  const [inspecting, setInspecting] = useState(false)
  const [recovering, setRecovering] = useState(false)
  const [busyDepId, setBusyDepId] = useState<string | null>(null)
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

  const recoverAll = async (hostId?: string) => {
    setRecovering(true)
    try {
      const res = await api<{ results: { project_name: string; host_name: string; success: boolean; message: string }[] }>(
        '/api/recover-stopped',
        { method: 'POST', body: JSON.stringify({ host_id: hostId || '' }) },
      )
      const okCount = res.results.filter((r) => r.success).length
      const failCount = res.results.length - okCount
      onNotify(`恢复完成：成功拉起 ${okCount} 个服务${failCount > 0 ? `，失败 ${failCount} 个` : ''}`, failCount > 0)
      onRefresh()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setRecovering(false)
    }
  }

  const ackReboot = async (hostId: string) => {
    await api(`/api/hosts/${hostId}/ack-reboot`, { method: 'POST' })
    onRefresh()
  }

  const controlDep = async (dep: Deployment, action: 'start' | 'stop' | 'restart') => {
    setBusyDepId(dep.id)
    try {
      await api(`/api/deployments/${dep.id}/control`, {
        method: 'POST',
        body: JSON.stringify({ action }),
      })
      onNotify(`${dep.project_name} 已执行 ${action}`)
      onRefresh()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBusyDepId(null)
    }
  }

  const hosts = data?.hosts || []
  const deployments = data?.deployments || []
  const depsByHost = new Map<string, Deployment[]>()
  for (const d of deployments) {
    depsByHost.set(d.host_id, [...(depsByHost.get(d.host_id) || []), d])
  }

  const filteredHosts = useMemo(() => {
    const q = search.trim().toLowerCase()
    return hosts.filter((h) => {
      const hDeps = depsByHost.get(h.id) || []
      if (onlyAbnormal) {
        const hasIssue =
          h.status === 'offline' ||
          h.rebooted_recently ||
          hDeps.some((d) => d.runtime_status === 'stopped' || d.runtime_status === 'failed')
        if (!hasIssue) return false
      }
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
  }, [hosts, deployments, search, onlyAbnormal])

  const needAttention = (data?.rebooted_hosts || 0) > 0 || (data?.stopped_deps || 0) > 0

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="min-w-0">
          <h1 className="text-xl font-semibold tracking-tight text-slate-100">巡检与重启恢复大盘</h1>
          <p className="mt-1 text-xs text-slate-400">
            实时掌握所有目标机器状态、重启告警与托管服务存活情况，异常时一键拉起恢复
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <button
            onClick={onOpenQuickDeploy}
            className="inline-flex h-9 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg bg-indigo-600 px-3.5 text-xs font-medium text-white shadow hover:bg-indigo-500"
          >
            <Zap className="h-3.5 w-3.5" /> 一键快速部署新服务
          </button>
          <button
            disabled={inspecting}
            onClick={inspectAll}
            className="inline-flex h-9 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border border-slate-700 bg-slate-800 px-3.5 text-xs font-medium text-slate-100 hover:bg-slate-700 disabled:opacity-50"
          >
            {inspecting ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
            全量巡检机器与服务
          </button>
          {(data?.stopped_deps || 0) > 0 && (
            <button
              disabled={recovering}
              onClick={() => recoverAll()}
              className="inline-flex h-9 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg bg-amber-500 px-3.5 text-xs font-semibold text-black shadow hover:bg-amber-400 disabled:opacity-50"
            >
              {recovering ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Zap className="h-3.5 w-3.5" />}
              一键恢复异常服务 ({data?.stopped_deps})
            </button>
          )}
        </div>
      </div>

      {/* KPI Cards */}
      <div className="grid grid-cols-2 gap-3.5 lg:grid-cols-4">
        <StatCard label="受管机器" value={`${data?.online_hosts ?? 0} / ${data?.hosts_count ?? 0}`} sub="在线 / 总计" accent="text-indigo-400" />
        <StatCard label="运行中服务" value={String(data?.running_deps ?? 0)} sub={`共 ${deployments.length} 个部署实例`} accent="text-emerald-400" />
        <StatCard
          label="已停止 / 异常服务"
          value={String(data?.stopped_deps ?? 0)}
          sub={(data?.stopped_deps || 0) > 0 ? '可点击一键拉起恢复' : '全部健康运行'}
          accent={(data?.stopped_deps || 0) > 0 ? 'text-rose-400' : 'text-slate-200'}
        />
        <StatCard
          label="近期重启机器"
          value={String(data?.rebooted_hosts ?? 0)}
          sub={(data?.rebooted_hosts || 0) > 0 ? '系统启动时间发生变化' : '未检测到异常重启'}
          accent={(data?.rebooted_hosts || 0) > 0 ? 'text-amber-400' : 'text-slate-200'}
        />
      </div>

      {/* Attention Banner */}
      {needAttention && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-500/35 bg-amber-500/10 px-4 py-3 text-xs text-amber-200">
          <div className="flex min-w-0 flex-1 items-center gap-2.5">
            <AlertTriangle className="h-4 w-4 shrink-0 text-amber-400" />
            <span className="leading-relaxed">
              {(data?.rebooted_hosts || 0) > 0 && `检测到 ${data?.rebooted_hosts} 台远程机器发生过重启；`}
              {(data?.stopped_deps || 0) > 0 && `当前有 ${data?.stopped_deps} 个服务处于停止或异常状态。`}
              建议点击右侧按钮立即拉起并核对状态。
            </span>
          </div>
          <button
            disabled={recovering}
            onClick={() => recoverAll()}
            className="inline-flex h-8 shrink-0 items-center whitespace-nowrap rounded-lg bg-amber-500 px-3 text-xs font-semibold text-black hover:bg-amber-400"
          >
            立即恢复全部
          </button>
        </div>
      )}

      {/* Fleet Search & Abnormal Filter */}
      {hosts.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="relative min-w-[240px] flex-1 max-w-md">
            <Search className="pointer-events-none absolute left-3 top-2.5 h-4 w-4 text-slate-500" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="搜索机器名称、IP、分组、服务或域名..."
              className="ui-input pl-9"
            />
          </div>
          <button
            type="button"
            onClick={() => setOnlyAbnormal((v) => !v)}
            className={`inline-flex h-9 items-center gap-1.5 rounded-lg border px-3 text-xs font-medium transition ${
              onlyAbnormal
                ? 'border-amber-500/50 bg-amber-500/15 text-amber-300'
                : 'border-slate-700 bg-slate-900 text-slate-400 hover:text-slate-200'
            }`}
          >
            <AlertTriangle className="h-3.5 w-3.5" />
            仅看异常 / 离线 / 重启机器
          </button>
        </div>
      )}

      {/* Fleet Host Cards */}
      {hosts.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-slate-800 bg-slate-900/40 p-12 text-center">
          <Server className="mx-auto h-8 w-8 text-slate-600" />
          <p className="mt-3 text-sm font-medium text-slate-300">还没有添加任何目标机器</p>
          <p className="mt-1 text-xs text-slate-500">请先前往左侧「机器管理」添加一台 Ubuntu / Debian 服务器并测试 SSH + sudo 连接。</p>
        </div>
      ) : filteredHosts.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-slate-800 bg-slate-900/40 p-10 text-center text-xs text-slate-500">
          没有匹配当前筛选条件的机器或服务
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
          {filteredHosts.map((h) => {
            const hostDeps = depsByHost.get(h.id) || []
            const stoppedOnHost = hostDeps.filter((d) => d.runtime_status === 'stopped' || d.runtime_status === 'failed').length
            const isOnline = h.status === 'online'
            return (
              <div key={h.id} className="ui-card flex flex-col overflow-hidden">
                <div className="border-b border-slate-800/80 p-4">
                  <div className="flex items-start justify-between gap-3">
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span
                          className={`h-2.5 w-2.5 shrink-0 rounded-full ${
                            isOnline ? 'bg-emerald-400' : h.status === 'offline' ? 'bg-rose-500' : 'bg-slate-500'
                          }`}
                        />
                        <h3 className="truncate font-semibold text-slate-100">{h.name}</h3>
                        <span className="shrink-0 rounded bg-slate-800 px-1.5 py-0.5 text-[12px] text-slate-400">{h.group_name}</span>
                        <span className="shrink-0 rounded bg-indigo-500/15 px-1.5 py-0.5 font-mono text-[12px] text-indigo-300">{h.arch || 'amd64'}</span>
                        {h.jump_host_id && (
                          <span className="shrink-0 rounded bg-violet-500/15 px-1.5 py-0.5 text-[11px] font-medium text-violet-300">
                            经跳板: {h.jump_host_name || '已配置'}
                          </span>
                        )}
                        {h.rebooted_recently && (
                          <button
                            onClick={() => ackReboot(h.id)}
                            title="点击确认已处理重启提醒"
                            className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded bg-amber-500/20 px-2 py-0.5 text-[12px] font-medium text-amber-300 hover:bg-amber-500/30"
                          >
                            <AlertTriangle className="h-3 w-3" /> 近期重启过 (消警)
                          </button>
                        )}
                      </div>
                      <div className="mt-1.5 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 font-mono text-[12px] text-slate-400">
                        <span>{h.username}@{h.host}:{h.port}</span>
                        {h.os_info && <span className="text-slate-500">· {h.os_info}</span>}
                        {h.uptime_text && <span className="text-slate-500">· {h.uptime_text}</span>}
                      </div>
                    </div>

                    <div className="flex shrink-0 items-center gap-1.5">
                      {stoppedOnHost > 0 && (
                        <button
                          onClick={() => recoverAll(h.id)}
                          className="inline-flex h-8 items-center whitespace-nowrap rounded-lg bg-amber-500/20 px-2.5 text-[12px] font-medium text-amber-300 hover:bg-amber-500/30"
                        >
                          拉起({stoppedOnHost})
                        </button>
                      )}
                      <button
                        onClick={() => onOpenInit(h)}
                        className="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-slate-700/90 bg-slate-800/80 text-slate-300 hover:border-amber-500/40 hover:text-amber-300"
                        title="新机环境初始化"
                      >
                        <Wrench className="h-3.5 w-3.5" />
                      </button>
                      <button
                        onClick={() => onOpenTerminal(h)}
                        className="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-slate-700/90 bg-slate-800/80 text-slate-300 hover:border-emerald-500/40 hover:text-emerald-300"
                        title="免密 Web SSH 终端"
                      >
                        <Terminal className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>

                  {/* Resource bars + tool badges */}
                  <div className="mt-3.5 grid grid-cols-3 gap-3 text-[12px]">
                    <MetricBar label="CPU" value={h.cpu_usage} probed={isOnline} />
                    <MetricBar label="内存" value={h.mem_usage} probed={isOnline} />
                    <MetricBar label="磁盘 /" value={h.disk_usage} probed={isOnline} />
                  </div>
                  <div className="mt-3 flex flex-wrap items-center gap-1.5">
                    {(['caddy', 'node', 'python', 'uv', 'docker', 'rsync'] as const).map((k) => (
                      <span
                        key={k}
                        className={`rounded px-1.5 py-0.5 font-mono text-[11px] leading-4 ${
                          h.installed_tools?.[k]
                            ? 'bg-emerald-500/15 text-emerald-300 ring-1 ring-inset ring-emerald-500/20'
                            : 'bg-slate-800/60 text-slate-600'
                        }`}
                      >
                        {k}
                      </span>
                    ))}
                  </div>
                </div>

                {/* Services on this host */}
                <div className="flex-1 divide-y divide-slate-800/60 bg-slate-950/40">
                  {hostDeps.length === 0 ? (
                    <div className="px-4 py-4 text-xs text-slate-500">该机器暂未关联部署实例</div>
                  ) : (
                    hostDeps.map((d) => (
                      <div key={d.id} className="flex items-center justify-between gap-3 px-4 py-2.5 text-xs">
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <StatusBadge status={d.runtime_status} />
                            <span className="truncate font-medium text-slate-200">{d.project_name}</span>
                            {d.instance_name && (
                              <span className="shrink-0 rounded bg-amber-500/15 px-1.5 py-0.5 font-mono text-[11px] text-amber-300">
                                {d.instance_name}
                              </span>
                            )}
                            <span
                              className={`shrink-0 rounded px-1.5 py-0.5 font-mono text-[11px] ${
                                d.process_mode === 'docker'
                                  ? 'bg-sky-500/15 text-sky-300'
                                  : 'bg-slate-800 text-slate-400'
                              }`}
                            >
                              {d.process_mode}
                            </span>
                            {d.current_release && (
                              <span className="shrink-0 font-mono text-[11px] text-slate-500">{d.current_release}</span>
                            )}
                            {(() => {
                              const liveUrl = getCaddyLiveUrl(d)
                              return liveUrl ? (
                                <a
                                  href={liveUrl}
                                  target="_blank"
                                  rel="noreferrer"
                                  className="inline-flex shrink-0 items-center gap-0.5 rounded bg-cyan-500/15 px-1.5 py-0.5 font-mono text-[11px] text-cyan-300 hover:bg-cyan-500/25"
                                  title={`新标签页打开 ${liveUrl}`}
                                >
                                  {d.caddy_config?.listen_addr}
                                  <ExternalLink className="h-2.5 w-2.5" />
                                </a>
                              ) : null
                            })()}
                          </div>
                          {d.last_status_msg && (
                            <div className="mt-0.5 truncate text-[12px] text-slate-500" title={d.last_status_msg}>
                              {d.last_status_msg}
                            </div>
                          )}
                        </div>
                        <div className="flex shrink-0 items-center gap-1">
                          {d.runtime_status !== 'running' && d.process_mode !== 'static' && (
                            <button
                              disabled={busyDepId === d.id}
                              onClick={() => controlDep(d, 'start')}
                              className="inline-flex h-7 items-center gap-1 whitespace-nowrap rounded-md border px-2 text-[12px] font-medium border-hairline bg-canvas text-body shadow-xs hover:border-hairline-strong hover:bg-surface hover:text-ink"
                            >
                              <Play className="h-3 w-3" /> 拉起
                            </button>
                          )}
                          {d.process_mode !== 'static' && (
                            <button
                              disabled={busyDepId === d.id}
                              onClick={() => controlDep(d, 'restart')}
                              className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-slate-700 bg-slate-800 text-slate-300 hover:text-slate-100"
                              title="重启服务"
                            >
                              <RotateCw className={`h-3 w-3 ${busyDepId === d.id ? 'animate-spin' : ''}`} />
                            </button>
                          )}
                          {d.process_mode !== 'legacy' && (
                            <button
                              onClick={() => onOpenDeploy(d, true)}
                              className="inline-flex h-7 items-center gap-1 whitespace-nowrap rounded-md bg-indigo-600 px-2.5 text-[12px] font-medium text-white hover:bg-indigo-500"
                              title="不经二次确认，直接构建并增量发版"
                            >
                              <Zap className="h-3 w-3" /> 一键发版
                            </button>
                          )}
                          <button
                            onClick={() => onOpenDeploy(d, false)}
                            className="inline-flex h-7 items-center gap-1 whitespace-nowrap rounded-md border border-indigo-500/40 bg-indigo-500/15 px-2 text-[12px] font-medium text-indigo-300 hover:bg-indigo-500/25"
                            title="打开部署控制台（选历史产物 / 同步配置 / 秒级回滚）"
                          >
                            <Rocket className="h-3 w-3" /> 控制台
                          </button>
                          <button
                            onClick={() => onOpenCaddy(d)}
                            className={`inline-flex h-7 w-7 items-center justify-center rounded-md border ${
                              d.caddy_enabled
                                ? 'border-cyan-500/40 bg-cyan-500/15 text-cyan-300'
                                : 'border-slate-700 bg-slate-800 text-slate-400 hover:text-cyan-300'
                            }`}
                            title="Caddy 配置"
                          >
                            <Globe className="h-3 w-3" />
                          </button>
                          <button
                            onClick={() => onOpenLogs(d)}
                            className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-slate-700 bg-slate-800 text-slate-300 hover:text-slate-100"
                            title="实时日志"
                          >
                            <ScrollText className="h-3 w-3" />
                          </button>
                        </div>
                      </div>
                    ))
                  )}
                </div>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}

function StatCard({ label, value, sub, accent }: { label: string; value: string; sub: string; accent: string }) {
  return (
    <div className="ui-card flex flex-col justify-between p-4">
      <div className="flex items-center justify-between gap-2 text-xs text-slate-400">
        <span className="truncate font-medium">{label}</span>
        <Activity className="h-3.5 w-3.5 shrink-0 text-slate-600" />
      </div>
      <div className={`mt-2.5 text-2xl font-semibold leading-none tabular-nums ${accent}`}>{value}</div>
      <div className="mt-2 truncate text-[12px] text-slate-500">{sub}</div>
    </div>
  )
}

function MetricBar({ label, value, probed }: { label: string; value: number; probed: boolean }) {
  const pct = probed ? Math.min(100, Math.max(0, Math.round(value || 0))) : 0
  const barColor = pct >= 85 ? 'bg-rose-500' : pct >= 65 ? 'bg-amber-400' : 'bg-indigo-500'
  return (
    <div>
      <div className="mb-1 flex items-center justify-between text-slate-400">
        <span>{label}</span>
        <span className="font-mono tabular-nums text-slate-300">{probed ? `${pct}%` : '—'}</span>
      </div>
      <div className="h-1.5 overflow-hidden rounded-full bg-slate-800">
        <div className={`h-full rounded-full transition-all ${barColor}`} style={{ width: `${pct}%` }} />
      </div>
    </div>
  )
}

export function StatusBadge({ status }: { status: string }) {
  if (status === 'running') {
    return (
      <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-full bg-emerald-500/15 px-2 py-0.5 text-[11px] font-medium text-emerald-300">
        <CheckCircle2 className="h-2.5 w-2.5" /> 运行中
      </span>
    )
  }
  if (status === 'stopped' || status === 'failed') {
    return (
      <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-full bg-rose-500/15 px-2 py-0.5 text-[11px] font-medium text-rose-300">
        <AlertTriangle className="h-2.5 w-2.5" /> {status === 'failed' ? '异常' : '已停止'}
      </span>
    )
  }
  return (
    <span className="inline-flex shrink-0 items-center whitespace-nowrap rounded-full bg-slate-800 px-2 py-0.5 text-[11px] text-slate-400">
      未检测
    </span>
  )
}
