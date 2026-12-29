/** 本机服务列表只使用导航插槽给出的项目名称。有效性未知时保留原服务和关联。 */
import { useMemo, useState } from 'react'
import { HardDrive, Loader2, Play, Plus, Search, Square } from 'lucide-react'
import { Card, EmptyState, Page, PageHeader, SearchField, Segmented, Toolbar } from '../runtime'
import { formatBytes } from '../runtime'
import type { LocalActions } from '../LocalModule'
import { formatCPU, formatDuration, isAbnormal, KIND_META, KindTag, StateBadge } from '../shared'
import type { LocalKind, LocalSnapshot } from '../types'
import { ServiceRowActions } from './ServiceRowActions'

type StateFilter = 'all' | 'running' | 'stopped' | 'abnormal'

/** 根据 services（快照列表）、loaded（加载标记）和 actions（本机操作端口）返回服务表格。未解析项目时暂停跳转。 */
export function LocalServicesPage({ services, loaded, actions }: { services: LocalSnapshot[]; loaded: boolean; actions: LocalActions }) {
  const [q, setQ] = useState('')
  const [stateF, setStateF] = useState<StateFilter>('all')
  const [kindF, setKindF] = useState<LocalKind | 'all'>('all')
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [batchBusy, setBatchBusy] = useState(false)

  const filtered = useMemo(() => {
    const qq = q.trim().toLowerCase()
    return services.filter((s) => {
      if (kindF !== 'all' && s.kind !== kindF) return false
      const st = s.status.state
      if (stateF === 'running' && st !== 'running') return false
      if (stateF === 'stopped' && (st === 'running' || isAbnormal(st))) return false
      if (stateF === 'abnormal' && !isAbnormal(st)) return false
      if (!qq) return true
      return [s.name, s.ref, s.group_name, s.notes, s.spec.command || '', s.usage.ports.join(' ')].some((f) => f.toLowerCase().includes(qq))
    })
  }, [services, q, stateF, kindF])

  const groups = useMemo(() => {
    const m = new Map<string, LocalSnapshot[]>()
    for (const s of filtered) {
      const g = s.group_name || '默认分组'
      m.set(g, [...(m.get(g) || []), s])
    }
    return [...m.entries()]
  }, [filtered])

  const kinds = useMemo(() => [...new Set(services.map((s) => s.kind))], [services])
  const toggle = (id: string) =>
    setSelected((prev) => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })

  const batch = async (action: 'start' | 'stop') => {
    setBatchBusy(true)
    const targets = services.filter((s) => selected.has(s.id))
    for (const s of targets) await actions.control(s, action)
    setBatchBusy(false)
    setSelected(new Set())
  }

  const countOf = (f: StateFilter) =>
    services.filter((s) => {
      const st = s.status.state
      if (f === 'running') return st === 'running'
      if (f === 'stopped') return st !== 'running' && !isAbnormal(st)
      if (f === 'abnormal') return isAbnormal(st)
      return true
    }).length

  return (
    <Page>
      <PageHeader
        title="服务列表"
        description="只显示手动纳管的服务。点击一行查看进程、日志、配置与资源曲线。"
      />

      <Toolbar
        end={
          selected.size > 0 ? (
            <>
              <span className="text-[13px] text-muted">已选 {selected.size} 项</span>
              <button disabled={batchBusy} onClick={() => batch('start')} className="ui-btn">
                {batchBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />} 批量启动
              </button>
              <button disabled={batchBusy} onClick={() => batch('stop')} className="ui-btn">
                <Square className="h-3.5 w-3.5" /> 批量停止
              </button>
            </>
          ) : undefined
        }
      >
        <SearchField value={q} onChange={setQ} placeholder="按名称 / 标识 / 端口过滤" />
        <Segmented
          value={stateF}
          onChange={setStateF}
          options={[
            { value: 'all', label: '全部', count: countOf('all') },
            { value: 'running', label: '运行中', count: countOf('running') },
            { value: 'stopped', label: '已停止', count: countOf('stopped') },
            { value: 'abnormal', label: '异常', count: countOf('abnormal') },
          ]}
        />
        {kinds.length > 1 && (
          <select value={kindF} onChange={(e) => setKindF(e.target.value as LocalKind | 'all')} className="ui-select h-9 w-32">
            <option value="all">全部类型</option>
            {kinds.map((k) => (
              <option key={k} value={k}>
                {KIND_META[k]?.label || k}
              </option>
            ))}
          </select>
        )}
      </Toolbar>

      {!loaded ? (
        <div className="ui-card space-y-3 p-5">
          {[0, 1, 2].map((i) => (
            <div key={i} className="ui-skeleton h-9 rounded-md" />
          ))}
        </div>
      ) : filtered.length === 0 ? (
        <EmptyState
          icon={services.length === 0 ? HardDrive : Search}
          title={services.length === 0 ? '还没有纳管任何本机服务' : '没有符合筛选条件的服务'}
          action={
            services.length === 0 ? (
              <button onClick={() => actions.openAdd()} className="ui-btn ui-btn-primary">
                <Plus className="h-4 w-4" /> 纳管本机服务
              </button>
            ) : undefined
          }
        />
      ) : (
        groups.map(([group, list]) => (
          <Card
            key={group}
            flush
            title={
              <span>
                {group} <span className="ml-1 font-mono text-[12px] font-normal text-muted">{list.length}</span>
              </span>
            }
          >
            <div className="overflow-x-auto">
              <table className="ui-table min-w-[900px] table-fixed">
                <thead>
                  <tr>
                    <th className="w-12" />
                    <th>名称</th>
                    <th className="w-32">状态</th>
                    <th className="w-24">PID</th>
                    <th className="w-20 text-right">CPU</th>
                    <th className="w-24 text-right">内存</th>
                    <th className="w-32">端口</th>
                    <th className="w-28">运行时长</th>
                    <th className="w-32 text-right">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {list.map((s) => {
                    const running = s.status.state === 'running'
                    // 项目还在加载、已回收或无权读取时都没有名称，不能据此判定永久删除。
                    const projectName = s.project_id ? actions.projectName(s.project_id) : undefined
                    return (
                      <tr key={s.id} onClick={() => actions.openDrawer(s)} className="cursor-pointer">
                        <td onClick={(e) => e.stopPropagation()}>
                          <input type="checkbox" aria-label={`选择 ${s.name}`} checked={selected.has(s.id)} onChange={() => toggle(s.id)} />
                        </td>
                        <td>
                          <div className="flex min-w-0 items-center gap-2">
                            <span className="truncate font-medium text-ink">{s.name}</span>
                            <KindTag kind={s.kind} scope={s.scope} />
                            {s.project_id && (
                              <button
                                type="button"
                                className="inline-flex shrink-0 items-center whitespace-nowrap rounded border border-hairline bg-canvas px-1.5 text-[11px] leading-[18px] text-tone-info hover:underline"
                                disabled={!projectName}
                                title={projectName ? '打开项目' : '暂时无法打开关联项目，请检查项目列表或回收站'}
                                onClick={(e) => {
                                  e.stopPropagation()
                                  actions.openProject(s.project_id!)
                                }}
                              >
                                项目 · {projectName || '暂不可用'}
                              </button>
                            )}
                          </div>
                          <div className="mt-0.5 truncate font-mono text-[11px] text-muted">
                            {s.ref || s.spec.command || (s.spec.match ? JSON.stringify(s.spec.match) : '')}
                          </div>
                        </td>
                        <td>
                          <StateBadge state={s.status.state} />
                          {s.status.error && (
                            <div className="mt-0.5 max-w-[180px] truncate text-[11px] text-tone-error" title={s.status.error}>
                              {s.status.error}
                            </div>
                          )}
                        </td>
                        <td className="font-mono text-body">
                          {s.status.main_pid || '—'}
                          {s.usage.procs > 1 && <span className="text-muted"> +{s.usage.procs - 1}</span>}
                        </td>
                        <td className="text-right font-mono tabular-nums text-ink">{running ? formatCPU(s.usage.cpu) : '—'}</td>
                        <td className="text-right font-mono tabular-nums text-ink">{s.usage.rss ? formatBytes(s.usage.rss) : '—'}</td>
                        <td className="truncate font-mono text-[12px] text-body">
                          {s.usage.ports.length ? s.usage.ports.slice(0, 4).map((p) => `:${p}`).join(' ') : '—'}
                        </td>
                        <td className="text-muted">{running ? formatDuration(s.status.since) : '—'}</td>
                        <td>
                          <div className="flex justify-end">
                            <ServiceRowActions svc={s} actions={actions} />
                          </div>
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
          </Card>
        ))
      )}
    </Page>
  )
}
