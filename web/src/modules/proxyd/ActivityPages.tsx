import { useCallback, useEffect, useState } from 'react'
import { Loader2, X } from 'lucide-react'
import { api, formatBytes, formatTime } from '../../api'
import { useShell } from '../../shell/context'
import { PageHeader, SearchField, Toolbar } from '../../ui/kit'
import { BASE, ErrorBox } from './shared'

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
  // The list re-sorts on every refresh; hold it still while the pointer is over it so rows don't
  // shift under a click on 「关闭连接」.
  const [hovering, setHovering] = useState(false)

  const load = useCallback(async () => {
    try {
      setData(await api(`${BASE}/connections`))
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [])
  useEffect(() => {
    if (!active || paused || hovering) return
    load()
    const t = setInterval(load, 2000)
    return () => clearInterval(t)
  }, [active, paused, hovering, load])

  const close = async (id?: string) => {
    try {
      await api(`${BASE}/connections${id ? '/' + encodeURIComponent(id) : ''}`, { method: 'DELETE' })
      notify(id ? '连接已关闭' : '已关闭全部连接')
      if (id) setData((d) => (d ? { ...d, connections: (d.connections || []).filter((c) => c.id !== id) } : d))
      else load()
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
      <PageHeader
        title="活动连接"
        description="经 proxyd 的实时连接，可按域名、进程或规则检索并逐条断开。"
        meta={
          <span>
            {data ? `${data.connections?.length || 0} 个活动连接 · 累计 ↑${formatBytes(data.uploadTotal || 0)} ↓${formatBytes(data.downloadTotal || 0)}` : '加载中…'}
            {data?.memory ? ` · 内存 ${formatBytes(data.memory)}` : ''}
          </span>
        }
      />
      <Toolbar
        end={
          <>
            <button type="button" onClick={() => setPaused((v) => !v)} className="ui-btn">
              {paused ? '继续刷新' : hovering ? '列表悬停中，已暂停' : '暂停刷新'}
            </button>
            <button
              type="button"
              disabled={!data?.connections?.length}
              onClick={() => confirm({ title: '关闭全部连接', description: '所有经 proxyd 的连接会被断开，应用会自动重连。', confirmLabel: '全部关闭', danger: true, onConfirm: () => close() })}
              className="ui-btn !text-tone-error"
            >
              全部关闭
            </button>
          </>
        }
      >
        <SearchField value={q} onChange={setQ} placeholder="域名 / IP / 进程 / 规则 / 出口" />
      </Toolbar>
      {err && <ErrorBox msg={err} />}
      <div className="ui-card overflow-x-auto" onMouseEnter={() => setHovering(true)} onMouseLeave={() => setHovering(false)}>
        <table className="ui-table">
          <thead>
            <tr>
              <th>目标</th>
              <th>进程</th>
              <th>规则</th>
              <th>出口链</th>
              <th className="text-right">↑ / ↓</th>
              <th className="text-right">开始</th>
              <th className="w-8" />
            </tr>
          </thead>
          <tbody>
            {conns.slice(0, 300).map((c) => {
              const m = c.metadata
              const host = m.host || m.sniffHost || m.destinationIP
              return (
                <tr key={c.id}>
                  <td className="max-w-[260px] truncate font-mono text-[12px] text-ink" title={`${host}:${m.destinationPort}`}>
                    {host}:{m.destinationPort} <span className="text-muted-soft">{m.network}</span>
                  </td>
                  <td className="max-w-[120px] truncate text-muted">{m.process || '—'}</td>
                  <td className="max-w-[180px] truncate text-muted" title={c.rulePayload}>
                    {c.rule}
                    {c.rulePayload ? `(${c.rulePayload})` : ''}
                  </td>
                  <td className="max-w-[200px] truncate text-tone-info">{(c.chains || []).slice().reverse().join(' → ')}</td>
                  <td className="whitespace-nowrap text-right font-mono text-[12px] text-muted">
                    {formatBytes(c.upload)} / {formatBytes(c.download)}
                  </td>
                  <td className="whitespace-nowrap text-right text-[12px] text-muted">{c.start ? new Date(c.start).toLocaleTimeString('zh-CN', { hour12: false }) : ''}</td>
                  <td>
                    <button type="button" title="关闭连接" onClick={() => close(c.id)} className="rounded p-1 text-muted hover:bg-tone-error-soft hover:text-tone-error">
                      <X className="h-3.5 w-3.5" />
                    </button>
                  </td>
                </tr>
              )
            })}
            {data && conns.length === 0 && (
              <tr>
                <td colSpan={7} className="px-4 py-8 text-center text-muted">
                  {q ? '没有匹配的连接' : '暂无活动连接'}
                </td>
              </tr>
            )}
          </tbody>
        </table>
        {conns.length > 300 && <div className="px-4 py-2 text-[12px] text-muted">仅显示最近 300 条，可用搜索缩小范围</div>}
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
  const cls = (l?: string) => (l === 'error' ? 'text-tone-error' : l === 'warning' || l === 'warn' ? 'text-tone-warn' : 'text-body')

  return (
    <div className="space-y-6">
      <PageHeader title="运行日志" description="proxyd 最近的运行日志，按级别与关键字过滤。" />
      <Toolbar>
        <SearchField value={q} onChange={setQ} placeholder="过滤关键字" />
        <select className="ui-select h-9 w-32" value={level} onChange={(e) => setLevel(e.target.value)}>
          {LEVELS.map((l) => (
            <option key={l.id} value={l.id}>
              {l.label}
            </option>
          ))}
        </select>
      </Toolbar>
      {err && <ErrorBox msg={err} />}
      <div className="ui-card max-h-[70vh] overflow-auto p-4 font-mono text-[12px] leading-relaxed">
        {entries === null && <Loader2 className="h-4 w-4 animate-spin text-muted" />}
        {shown.map((e, i) => (
          <div key={i} className="flex gap-3">
            <span className="shrink-0 text-muted-soft">{formatTime(e.time).split(' ').pop()}</span>
            <span className={`whitespace-pre-wrap break-all ${cls(e.level)}`}>{e.line}</span>
          </div>
        ))}
        {entries && shown.length === 0 && <div className="text-muted">暂无日志</div>}
      </div>
    </div>
  )
}
