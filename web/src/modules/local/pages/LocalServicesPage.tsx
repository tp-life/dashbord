import { useMemo, useState } from 'react'
import { Loader2, Play, Plus, Search, Square } from 'lucide-react'
import { formatBytes } from '../../../api'
import type { LocalActions } from '../LocalModule'
import { btnPrimary, btnSecondary, formatCPU, formatDuration, isAbnormal, KIND_META, KindTag, StateBadge } from '../shared'
import type { LocalKind, LocalSnapshot } from '../types'
import { ServiceRowActions } from './ServiceRowActions'

type StateFilter = 'all' | 'running' | 'stopped' | 'abnormal'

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

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight text-slate-100">本机服务列表</h1>
          <p className="mt-1 text-xs text-slate-400">只显示手动纳管的服务；点击一行查看进程、日志、配置与资源曲线</p>
        </div>
        <button onClick={() => actions.openAdd()} className={btnPrimary}>
          <Plus className="h-3.5 w-3.5" /> 纳管本机服务
        </button>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <div className="relative w-64">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-500" />
          <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="按名称 / 标识 / 端口过滤…" className="ui-input pl-8" />
        </div>
        <select value={stateF} onChange={(e) => setStateF(e.target.value as StateFilter)} className="ui-select w-32">
          <option value="all">全部状态</option>
          <option value="running">运行中</option>
          <option value="stopped">已停止</option>
          <option value="abnormal">异常</option>
        </select>
        <select value={kindF} onChange={(e) => setKindF(e.target.value as LocalKind | 'all')} className="ui-select w-32">
          <option value="all">全部类型</option>
          {kinds.map((k) => (
            <option key={k} value={k}>
              {KIND_META[k]?.label || k}
            </option>
          ))}
        </select>
        {selected.size > 0 && (
          <div className="ml-auto flex items-center gap-2">
            <span className="text-xs text-slate-400">已选 {selected.size} 项</span>
            <button disabled={batchBusy} onClick={() => batch('start')} className={btnSecondary}>
              {batchBusy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />} 批量启动
            </button>
            <button disabled={batchBusy} onClick={() => batch('stop')} className={btnSecondary}>
              <Square className="h-3.5 w-3.5" /> 批量停止
            </button>
          </div>
        )}
      </div>

      {!loaded ? (
        <div className="py-16 text-center text-xs text-slate-500">
          <Loader2 className="mx-auto mb-2 h-4 w-4 animate-spin" /> 加载中…
        </div>
      ) : filtered.length === 0 ? (
        <div className="ui-card py-14 text-center text-xs text-slate-500">
          {services.length === 0 ? '还没有纳管任何本机服务' : '没有符合筛选条件的服务'}
        </div>
      ) : (
        groups.map(([group, list]) => (
          <div key={group} className="ui-card overflow-hidden">
            <div className="border-b border-slate-800/80 bg-slate-900/60 px-4 py-2 text-[11px] font-semibold text-slate-400">
              {group} <span className="font-normal text-slate-600">· {list.length}</span>
            </div>
            <div className="overflow-x-auto">
              <table className="w-full min-w-[900px] table-fixed text-left text-xs">
                <thead className="text-[10px] uppercase tracking-wide text-slate-500">
                  <tr>
                    <th className="w-11 px-4 py-2" />
                    <th className="px-2 py-2 font-medium">名称</th>
                    <th className="w-32 px-2 py-2 font-medium">状态</th>
                    <th className="w-24 px-2 py-2 font-medium">PID</th>
                    <th className="w-20 px-2 py-2 text-right font-medium">CPU</th>
                    <th className="w-24 px-2 py-2 text-right font-medium">内存</th>
                    <th className="w-32 px-4 py-2 font-medium">端口</th>
                    <th className="w-28 px-2 py-2 font-medium">运行时长</th>
                    <th className="w-40 px-4 py-2 text-right font-medium">操作</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-800/70">
                  {list.map((s) => {
                    const running = s.status.state === 'running'
                    return (
                      <tr key={s.id} onClick={() => actions.openDrawer(s)} className="cursor-pointer transition hover:bg-slate-800/40">
                        <td className="px-4 py-2.5" onClick={(e) => e.stopPropagation()}>
                          <input type="checkbox" checked={selected.has(s.id)} onChange={() => toggle(s.id)} className="accent-teal-500" />
                        </td>
                        <td className="px-2 py-2.5">
                          <div className="flex min-w-0 items-center gap-2">
                            <span className="truncate font-medium text-slate-100">{s.name}</span>
                            <KindTag kind={s.kind} scope={s.scope} />
                          </div>
                          <div className="truncate font-mono text-[10px] text-slate-500">
                            {s.ref || s.spec.command || (s.spec.match ? JSON.stringify(s.spec.match) : '')}
                          </div>
                        </td>
                        <td className="px-2 py-2.5">
                          <StateBadge state={s.status.state} />
                          {s.status.error && <div className="mt-0.5 max-w-[180px] truncate text-[10px] text-rose-300" title={s.status.error}>{s.status.error}</div>}
                        </td>
                        <td className="px-2 py-2.5 font-mono text-slate-300">
                          {s.status.main_pid || '—'}
                          {s.usage.procs > 1 && <span className="text-slate-500"> +{s.usage.procs - 1}</span>}
                        </td>
                        <td className="px-2 py-2.5 text-right font-mono tabular-nums text-slate-200">{running ? formatCPU(s.usage.cpu) : '—'}</td>
                        <td className="px-2 py-2.5 text-right font-mono tabular-nums text-slate-200">{s.usage.rss ? formatBytes(s.usage.rss) : '—'}</td>
                        <td className="truncate px-4 py-2.5 font-mono text-[11px] text-slate-300">
                          {s.usage.ports.length ? s.usage.ports.slice(0, 4).map((p) => `:${p}`).join(' ') : '—'}
                        </td>
                        <td className="px-2 py-2.5 text-slate-400">{running ? formatDuration(s.status.since) : '—'}</td>
                        <td className="px-4 py-2.5">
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
          </div>
        ))
      )}
    </div>
  )
}
