import { HardDrive, Plus } from 'lucide-react'
import { formatBytes } from '../../../api'
import type { LocalActions } from '../LocalModule'
import { btnPrimary, formatCPU, formatDuration, formatUptime, KindTag, Meter, StateBadge, stateDot } from '../shared'
import type { LocalOverview } from '../types'
import { ServiceRowActions } from './ServiceRowActions'

export function LocalOverviewPage({ data, actions }: { data: LocalOverview | null; actions: LocalActions }) {
  const host = data?.host
  const counts = data?.counts
  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="min-w-0">
          <h1 className="text-xl font-semibold tracking-tight text-slate-100">本机概览</h1>
          <p className="mt-1 text-xs text-slate-400">
            {host ? (
              <>
                {host.hostname} · {host.platform || host.os} · {host.arch} · {host.cpus} 核 · 已运行 {formatUptime(host.uptime)}
              </>
            ) : (
              '正在读取本机信息…'
            )}
          </p>
        </div>
        <button onClick={() => actions.openAdd()} className={btnPrimary}>
          <Plus className="h-3.5 w-3.5" /> 纳管本机服务
        </button>
      </div>

      <div className="grid grid-cols-2 gap-3.5 lg:grid-cols-4">
        <Meter label="CPU" pct={host?.cpu || 0} sub={host ? `负载 ${host.load1.toFixed(2)} / ${host.load5.toFixed(2)} / ${host.load15.toFixed(2)}` : ''} />
        <Meter label="内存" pct={host?.mem_pct || 0} sub={host ? `${formatBytes(host.mem_used)} / ${formatBytes(host.mem_total)}` : ''} />
        <Meter label="磁盘" pct={host?.disk_pct || 0} sub={host ? `${formatBytes(host.disk_used)} / ${formatBytes(host.disk_total)}` : ''} />
        <div className="ui-card p-4">
          <div className="text-xs text-slate-400">已纳管服务</div>
          <div className="mt-1 font-mono text-lg font-semibold tabular-nums text-slate-100">{counts?.total ?? 0}</div>
          <div className="mt-2 flex gap-3 text-[11px]">
            <span className="text-emerald-300">运行 {counts?.running ?? 0}</span>
            <span className="text-slate-400">停止 {counts?.stopped ?? 0}</span>
            <span className={counts?.abnormal ? 'text-rose-300' : 'text-slate-500'}>异常 {counts?.abnormal ?? 0}</span>
          </div>
        </div>
      </div>

      {data && data.services.length === 0 ? (
        <div className="ui-card flex flex-col items-center gap-3 px-6 py-14 text-center">
          <HardDrive className="h-8 w-8 text-slate-600" />
          <div className="text-sm font-medium text-slate-200">还没有纳管任何本机服务</div>
          <p className="max-w-md text-xs leading-relaxed text-slate-400">
            只有手动纳管的服务才会显示在这里。可以搜索本机已安装的 systemd / launchd / brew 服务和容器，
            也可以添加由面板托管的自定义进程，或绑定一个已经在运行的进程。
          </p>
          <button onClick={() => actions.openAdd()} className={btnPrimary}>
            <Plus className="h-3.5 w-3.5" /> 搜索并纳管
          </button>
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-3.5 md:grid-cols-2 xl:grid-cols-3">
          {(data?.services || []).map((s) => (
            <div
              key={s.id}
              onClick={() => actions.openDrawer(s)}
              className="ui-card cursor-pointer p-4 transition hover:border-slate-700"
            >
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className={`h-2.5 w-2.5 shrink-0 rounded-full ${stateDot(s.status.state)}`} />
                    <h3 className="truncate font-semibold text-slate-100">{s.name}</h3>
                  </div>
                  <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
                    <KindTag kind={s.kind} scope={s.scope} />
                    <StateBadge state={s.status.state} />
                  </div>
                </div>
                <ServiceRowActions svc={s} actions={actions} />
              </div>
              <div className="mt-3 grid grid-cols-3 gap-2 font-mono text-[11px]">
                <div>
                  <div className="text-slate-500">CPU</div>
                  <div className="text-slate-200">{s.status.state === 'running' ? formatCPU(s.usage.cpu) : '—'}</div>
                </div>
                <div>
                  <div className="text-slate-500">内存</div>
                  <div className="text-slate-200">{s.usage.rss ? formatBytes(s.usage.rss) : '—'}</div>
                </div>
                <div>
                  <div className="text-slate-500">运行</div>
                  <div className="truncate text-slate-200">{s.status.state === 'running' ? formatDuration(s.status.since) : '—'}</div>
                </div>
              </div>
              {(s.usage.ports.length > 0 || s.status.error) && (
                <div className="mt-2.5 flex flex-wrap gap-1">
                  {s.usage.ports.slice(0, 6).map((p) => (
                    <span key={p} className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[10px] text-slate-300">:{p}</span>
                  ))}
                  {s.status.error && <span className="truncate text-[10px] text-rose-300">{s.status.error}</span>}
                </div>
              )}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
