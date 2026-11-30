import { Cpu, HardDrive, Layers, MemoryStick, Plus } from 'lucide-react'
import { formatBytes } from '../../../api'
import { EmptyState, Page, PageHeader, Pill, StatGrid, StatTile, StatusDot, type Tone } from '../../../ui/kit'
import { useSamples } from '../../../ui/kit'
import type { LocalActions } from '../LocalModule'
import { formatCPU, formatDuration, formatUptime, isAbnormal, KindTag } from '../shared'
import type { LocalOverview } from '../types'
import { ServiceRowActions } from './ServiceRowActions'

const stateTone = (st?: string): Tone => (st === 'running' ? 'ok' : st === 'starting' || st === 'stopping' ? 'warn' : isAbnormal(st) ? 'error' : 'neutral')
const STATE_LABEL: Record<string, string> = { running: '运行中', stopped: '已停止', failed: '异常退出', starting: '启动中', stopping: '停止中', 'not-found': '不存在', unknown: '未知' }

export function LocalOverviewPage({ data, actions }: { data: LocalOverview | null; actions: LocalActions }) {
  const host = data?.host
  const counts = data?.counts
  const cpuHist = useSamples(host?.cpu, data)
  const memHist = useSamples(host?.mem_pct, data)

  return (
    <Page>
      <PageHeader
        title="本机概览"
        description="本机资源占用与已纳管服务的运行状态，每 5 秒刷新。"
        meta={
          host ? (
            <>
              <span className="font-medium text-ink">{host.hostname}</span>
              <span>{host.platform || host.os}</span>
              <span className="font-mono">{host.arch}</span>
              <span>{host.cpus} 核</span>
              <span>已运行 {formatUptime(host.uptime)}</span>
            </>
          ) : (
            <span>正在读取本机信息…</span>
          )
        }
      />

      <StatGrid>
        <StatTile
          label="CPU"
          icon={Cpu}
          value={Math.round(host?.cpu || 0)}
          unit="%"
          tone={(host?.cpu || 0) >= 90 ? 'error' : (host?.cpu || 0) >= 70 ? 'warn' : 'neutral'}
          hint={host ? `负载 ${host.load1.toFixed(2)} · ${host.load5.toFixed(2)} · ${host.load15.toFixed(2)}` : '—'}
          spark={cpuHist}
        />
        <StatTile
          label="内存"
          icon={MemoryStick}
          value={Math.round(host?.mem_pct || 0)}
          unit="%"
          tone={(host?.mem_pct || 0) >= 90 ? 'error' : (host?.mem_pct || 0) >= 70 ? 'warn' : 'neutral'}
          hint={host ? `${formatBytes(host.mem_used)} / ${formatBytes(host.mem_total)}` : '—'}
          spark={memHist}
        />
        <StatTile
          label="磁盘"
          icon={HardDrive}
          value={Math.round(host?.disk_pct || 0)}
          unit="%"
          hint={host ? `${formatBytes(host.disk_used)} / ${formatBytes(host.disk_total)}` : '—'}
          meter={host?.disk_pct || 0}
        />
        <StatTile
          label="已纳管服务"
          icon={Layers}
          value={counts?.total ?? 0}
          hint={
            <span className="flex gap-3">
              <span>
                运行 <span className="font-medium text-tone-ok">{counts?.running ?? 0}</span>
              </span>
              <span>停止 {counts?.stopped ?? 0}</span>
              <span>
                异常 <span className={counts?.abnormal ? 'font-medium text-tone-error' : ''}>{counts?.abnormal ?? 0}</span>
              </span>
            </span>
          }
          meter={counts?.total ? ((counts.running || 0) / counts.total) * 100 : 0}
        />
      </StatGrid>

      {data && data.services.length === 0 ? (
        <EmptyState
          icon={HardDrive}
          title="还没有纳管任何本机服务"
          description="可以搜索本机已安装的 systemd / launchd / brew 服务和容器，也可以添加由面板托管的自定义进程，或绑定一个已经在运行的进程。"
          action={
            <button onClick={() => actions.openAdd()} className="ui-btn ui-btn-primary">
              <Plus className="h-4 w-4" /> 搜索并纳管
            </button>
          }
        />
      ) : (
        <section>
          <div className="mb-3 flex items-baseline justify-between">
            <h2 className="text-sm font-semibold text-ink">服务</h2>
            <span className="text-[12px] text-muted">点击卡片查看进程、日志与资源曲线</span>
          </div>
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
            {(data?.services || []).map((s) => {
              const running = s.status.state === 'running'
              const tone = stateTone(s.status.state)
              return (
                <div
                  key={s.id}
                  role="button"
                  tabIndex={0}
                  onClick={() => actions.openDrawer(s)}
                  onKeyDown={(e) => e.key === 'Enter' && actions.openDrawer(s)}
                  className="ui-card ui-card-link flex cursor-pointer flex-col p-5"
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <StatusDot tone={tone} live={running} />
                        <h3 className="truncate text-[15px] font-semibold text-ink">{s.name}</h3>
                      </div>
                      <div className="mt-2 flex flex-wrap items-center gap-1.5">
                        <KindTag kind={s.kind} scope={s.scope} />
                        <Pill tone={tone}>{STATE_LABEL[s.status.state] || s.status.state}</Pill>
                      </div>
                    </div>
                    <ServiceRowActions svc={s} actions={actions} />
                  </div>
                  <dl className="mt-4 grid grid-cols-3 divide-x divide-hairline-soft rounded-md border border-hairline-soft bg-surface/60 py-2.5 text-[12px]">
                    {[
                      ['CPU', running ? formatCPU(s.usage.cpu) : '—'],
                      ['内存', s.usage.rss ? formatBytes(s.usage.rss) : '—'],
                      ['运行', running ? formatDuration(s.status.since) : '—'],
                    ].map(([k, v]) => (
                      <div key={k} className="min-w-0 px-3">
                        <dt className="text-muted">{k}</dt>
                        <dd className="mt-0.5 truncate font-mono text-[13px] tabular-nums text-ink">{v}</dd>
                      </div>
                    ))}
                  </dl>
                  {(s.usage.ports.length > 0 || s.status.error) && (
                    <div className="mt-3 flex flex-wrap items-center gap-1.5">
                      {s.usage.ports.slice(0, 6).map((p) => (
                        <span key={p} className="font-mono text-[11px] text-muted">
                          :{p}
                        </span>
                      ))}
                      {s.status.error && <span className="truncate text-[12px] text-tone-error">{s.status.error}</span>}
                    </div>
                  )}
                </div>
              )
            })}
          </div>
        </section>
      )}
    </Page>
  )
}
