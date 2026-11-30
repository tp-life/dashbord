import { useCallback, useEffect, useState } from 'react'
import { ListFilter, Loader2, Search, X } from 'lucide-react'
import { api, formatBytes, formatTime } from '../../api'
import { useShell } from '../../shell/context'
import { BASE } from './shared'

// ---------------------------------------------------------------- connections

interface Conn {
  id: string
  metadata: { network?: string; type?: string; sourceIP?: string; destinationIP?: string; destinationPort?: string; host?: string; sniffHost?: string; process?: string }
  upload: number
  download: number
  start: string
  chains?: string[]
  rule?: string
  rulePayload?: string
}

export function ConnectionsTab({ active }: { active: boolean }) {
  const { notify, confirm } = useShell()
  const [data, setData] = useState<{ connections: Conn[] | null; uploadTotal?: number; downloadTotal?: number; memory?: number } | null>(null)
  const [err, setErr] = useState('')
  const [q, setQ] = useState('')
  const [paused, setPaused] = useState(false)

  const load = useCallback(async () => {
    try {
      setData(await api(`${BASE}/connections`))
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [])
  useEffect(() => {
    if (!active || paused) return
    load()
    const t = setInterval(load, 2000)
    return () => clearInterval(t)
  }, [active, paused, load])

  const close = async (id?: string) => {
    try {
      await api(`${BASE}/connections${id ? '/' + encodeURIComponent(id) : ''}`, { method: 'DELETE' })
      notify(id ? '连接已关闭' : '已关闭全部连接')
      load()
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const conns = (data?.connections || [])
    .filter((c) => {
      if (!q) return true
      const m = c.metadata
      return [m.host, m.sniffHost, m.destinationIP, m.process, c.rule, c.rulePayload, ...(c.chains || [])].some((v) => v?.toLowerCase().includes(q.toLowerCase()))
    })
    .sort((a, b) => (b.start || '').localeCompare(a.start || ''))

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-[22px] font-semibold leading-tight tracking-[-0.01em] text-ink">连接</h1>
          <div className="mt-2 text-[12px] text-muted">
            {data ? `${data.connections?.length || 0} 个活动连接 · 累计 ↑${formatBytes(data.uploadTotal || 0)} ↓${formatBytes(data.downloadTotal || 0)}` : '加载中…'}
            {data?.memory ? ` · 内存 ${formatBytes(data.memory)}` : ''}
          </div>
        </div>
        <div className="flex items-center gap-2">
          <div className="relative">
            <Search className="pointer-events-none absolute left-2 top-2 h-3.5 w-3.5 text-slate-500" />
            <input className="ui-input-sm w-56 pl-7" value={q} onChange={(e) => setQ(e.target.value)} placeholder="域名 / IP / 进程 / 规则 / 出口" />
          </div>
          <button type="button" onClick={() => setPaused((v) => !v)} className="h-8 rounded-lg border border-slate-700 px-3 text-xs text-slate-300 hover:bg-slate-800">
            {paused ? '继续刷新' : '暂停刷新'}
          </button>
          <button
            type="button"
            disabled={!data?.connections?.length}
            onClick={() => confirm({ title: '关闭全部连接', description: '所有经 proxyd 的连接会被断开，应用会自动重连。', confirmLabel: '全部关闭', danger: true, onConfirm: () => close() })}
            className="h-8 rounded-lg border border-rose-500/40 px-3 text-xs text-rose-300 hover:bg-rose-500/10 disabled:opacity-40"
          >
            全部关闭
          </button>
        </div>
      </div>
      {err && <div className="rounded-lg border border-hairline border-l-[3px] border-l-tone-error bg-canvas shadow-xs p-3 text-xs text-body">{err}</div>}
      <div className="ui-card overflow-x-auto">
        <table className="w-full text-xs">
          <thead className="bg-slate-950/60 text-[12px] text-slate-500">
            <tr>
              <th className="px-3 py-2 text-left font-medium">目标</th>
              <th className="px-3 py-2 text-left font-medium">进程</th>
              <th className="px-3 py-2 text-left font-medium">规则</th>
              <th className="px-3 py-2 text-left font-medium">出口链</th>
              <th className="px-3 py-2 text-right font-medium">↑ / ↓</th>
              <th className="px-3 py-2 text-right font-medium">开始</th>
              <th className="w-8" />
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-800">
            {conns.slice(0, 300).map((c) => {
              const m = c.metadata
              const host = m.host || m.sniffHost || m.destinationIP
              return (
                <tr key={c.id} className="hover:bg-slate-800/30">
                  <td className="max-w-[260px] truncate px-3 py-1.5 font-mono text-[12px] text-slate-200" title={`${host}:${m.destinationPort}`}>
                    {host}:{m.destinationPort} <span className="text-slate-600">{m.network}</span>
                  </td>
                  <td className="max-w-[120px] truncate px-3 py-1.5 text-slate-400">{m.process || '—'}</td>
                  <td className="max-w-[180px] truncate px-3 py-1.5 text-slate-400" title={c.rulePayload}>
                    {c.rule}
                    {c.rulePayload ? `(${c.rulePayload})` : ''}
                  </td>
                  <td className="max-w-[200px] truncate px-3 py-1.5 text-sky-300">{(c.chains || []).slice().reverse().join(' → ')}</td>
                  <td className="whitespace-nowrap px-3 py-1.5 text-right font-mono text-[12px] text-slate-400">
                    {formatBytes(c.upload)} / {formatBytes(c.download)}
                  </td>
                  <td className="whitespace-nowrap px-3 py-1.5 text-right text-[12px] text-slate-500">{c.start ? new Date(c.start).toLocaleTimeString('zh-CN', { hour12: false }) : ''}</td>
                  <td className="px-1">
                    <button type="button" title="关闭连接" onClick={() => close(c.id)} className="rounded p-1 text-slate-500 hover:bg-rose-500/10 hover:text-rose-300">
                      <X className="h-3.5 w-3.5" />
                    </button>
                  </td>
                </tr>
              )
            })}
            {data && conns.length === 0 && (
              <tr>
                <td colSpan={7} className="px-4 py-8 text-center text-slate-500">
                  {q ? '没有匹配的连接' : '暂无活动连接'}
                </td>
              </tr>
            )}
          </tbody>
        </table>
        {conns.length > 300 && <div className="px-4 py-2 text-[12px] text-slate-500">仅显示最近 300 条，可用搜索缩小范围</div>}
      </div>
    </div>
  )
}

// ---------------------------------------------------------------- logs

const LEVELS = [
  { id: '', label: '全部' },
  { id: 'info', label: 'info' },
  { id: 'warning', label: 'warning' },
  { id: 'error', label: 'error' },
]

export function LogsTab({ active }: { active: boolean }) {
  const [entries, setEntries] = useState<{ time: string; line: string; level?: string }[] | null>(null)
  const [level, setLevel] = useState('')
  const [q, setQ] = useState('')
  const [err, setErr] = useState('')

  const load = useCallback(async () => {
    try {
      const r = await api<{ entries: { time: string; line: string; level?: string }[] | null }>(`${BASE}/logs?tail=500${level ? '&level=' + level : ''}`)
      setEntries(r.entries || [])
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [level])
  useEffect(() => {
    if (!active) return
    load()
    const t = setInterval(load, 3000)
    return () => clearInterval(t)
  }, [active, load])

  const shown = (entries || []).filter((e) => !q || e.line.toLowerCase().includes(q.toLowerCase())).reverse()
  const cls = (l?: string) => (l === 'error' ? 'text-rose-300' : l === 'warning' || l === 'warn' ? 'text-amber-300' : 'text-slate-300')

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <h1 className="text-[22px] font-semibold leading-tight tracking-[-0.01em] text-ink">日志</h1>
        <div className="flex items-center gap-2">
          <ListFilter className="h-3.5 w-3.5 text-slate-500" />
          <select className="ui-select-sm" value={level} onChange={(e) => setLevel(e.target.value)}>
            {LEVELS.map((l) => (
              <option key={l.id} value={l.id}>
                {l.label}
              </option>
            ))}
          </select>
          <input className="ui-input-sm w-56" value={q} onChange={(e) => setQ(e.target.value)} placeholder="过滤关键字" />
        </div>
      </div>
      {err && <div className="rounded-lg border border-hairline border-l-[3px] border-l-tone-error bg-canvas shadow-xs p-3 text-xs text-body">{err}</div>}
      <div className="ui-card max-h-[70vh] overflow-auto ui-code p-3 font-mono text-[12px] leading-relaxed">
        {entries === null && <Loader2 className="h-4 w-4 animate-spin text-slate-500" />}
        {shown.map((e, i) => (
          <div key={i} className="flex gap-3">
            <span className="shrink-0 text-slate-600">{formatTime(e.time).split(' ').pop()}</span>
            <span className={`whitespace-pre-wrap break-all ${cls(e.level)}`}>{e.line}</span>
          </div>
        ))}
        {entries && shown.length === 0 && <div className="text-slate-500">暂无日志</div>}
      </div>
    </div>
  )
}
