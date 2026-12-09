import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Activity, FileCog, Hammer, Info, ListTree, Loader2, Pause, Play, RefreshCw, RotateCw, Save, ScrollText, Search, Square, Trash2, X } from 'lucide-react'
import { api, formatBytes, formatTime, wsUrl } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import { useShell } from '../../../shell/context'
import { modKey } from '../../../shell/platform'
import type { LocalActions } from '../LocalModule'
import { ServiceAboutPanel } from './ServiceAboutPanel'
import { btnIcon, btnPrimary, btnSecondary, formatCPU, formatDuration, KindTag, Sparkline, StateBadge } from '../shared'
import type { LocalConfigFile, LocalProcInfo, LocalSnapshot, MetricPoint } from '../types'
import { startPolling } from '../../../hooks/usePolling'
import { useFocusTrap } from '../../../ui/modal'

export type DrawerTab = 'overview' | 'processes' | 'logs' | 'config' | 'metrics'

const TABS: { id: DrawerTab; label: string; icon: any }[] = [
  { id: 'overview', label: '概览', icon: Info },
  { id: 'processes', label: '进程', icon: ListTree },
  { id: 'logs', label: '日志', icon: ScrollText },
  { id: 'config', label: '配置', icon: FileCog },
  { id: 'metrics', label: '资源', icon: Activity },
]

interface Props {
  service: LocalSnapshot | null
  initialTab: DrawerTab
  actions: LocalActions
  onClose: () => void
  /** A modal (e.g. editing this service) is open above the drawer: Esc belongs to it. */
  covered?: boolean
}

export function LocalServiceDrawer({ service, initialTab, actions, onClose, covered }: Props) {
  const { confirm } = useShell()
  const [tab, setTab] = useState<DrawerTab>(initialTab)
  const id = service?.id
  useEffect(() => {
    if (id) setTab(initialTab)
  }, [id, initialTab])
  // Path of the config file with unsaved edits (set by ConfigTab), so leaving the editor asks first.
  const unsavedRef = useRef<string | null>(null)
  const setUnsaved = useCallback((path: string | null) => {
    unsavedRef.current = path
  }, [])
  const leaveEditor = (then: () => void) => {
    const path = unsavedRef.current
    if (!path) return then()
    confirm({
      title: '放弃未保存的修改？',
      description: path,
      confirmLabel: '放弃修改',
      danger: true,
      onConfirm: () => {
        unsavedRef.current = null
        then()
      },
    })
  }
  const requestClose = () => leaveEditor(onClose)
  useEscape(Boolean(service) && !covered, requestClose)
  const layerRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(layerRef, Boolean(service), 'container')
  if (!service) return null

  const s = service
  const busy = actions.busy[s.id]
  const running = s.status.state === 'running' || s.status.state === 'starting'

  return (
    <div
      ref={layerRef}
      className="ui-overlay ui-overlay-drawer fixed inset-0 z-50 flex justify-end"
      // mousedown, not click: a text selection dragged out of the drawer ends with a click on the backdrop.
      onMouseDown={(e) => e.target === e.currentTarget && requestClose()}
    >
      <div role="dialog" aria-modal="true" aria-label={`本机服务 · ${s.name}`} className="flex h-full w-full max-w-4xl flex-col border-l border-hairline-soft bg-surface pb-[env(safe-area-inset-bottom)] pt-[env(safe-area-inset-top)] shadow-2xl sm:pb-0 sm:pt-0">
        <div className="border-b border-hairline-soft bg-canvas px-4 pt-3 sm:px-5 sm:pt-3.5">
          <div className="flex flex-wrap items-start justify-between gap-2 sm:flex-nowrap sm:gap-3">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2">
                <h2 className="truncate font-semibold text-ink">{s.name}</h2>
                <KindTag kind={s.kind} scope={s.scope} />
                <StateBadge state={s.status.state} />
                {s.status.sub_state && <span className="text-[12px] text-muted">{s.status.sub_state}</span>}
              </div>
              <div className="mt-1 truncate font-mono text-[12px] text-muted">{s.ref || s.spec.command}</div>
            </div>
            <div className="flex shrink-0 items-center gap-1.5">
              {running ? (
                <button disabled={Boolean(busy)} onClick={() => actions.control(s, 'stop')} className={btnSecondary}>
                  {busy === 'stop' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Square className="h-3.5 w-3.5" />} 停止
                </button>
              ) : (
                <button disabled={Boolean(busy)} onClick={() => actions.control(s, 'start')} className={btnPrimary}>
                  {busy === 'start' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Play className="h-3.5 w-3.5" />} 启动
                </button>
              )}
              <button disabled={Boolean(busy)} onClick={() => actions.control(s, 'restart')} className={btnSecondary}>
                {busy === 'restart' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RotateCw className="h-3.5 w-3.5" />} 重启
              </button>
              <button onClick={requestClose} aria-label="关闭" className={btnIcon}>
                <X className="h-4 w-4" />
              </button>
            </div>
          </div>
          <div className="no-scrollbar mt-3 flex gap-1 overflow-x-auto">
            {TABS.map((t) => {
              const Icon = t.icon
              return (
                <button
                  key={t.id}
                  onClick={() => t.id !== tab && leaveEditor(() => setTab(t.id))}
                  className={`flex shrink-0 items-center gap-1.5 whitespace-nowrap border-b-2 px-3 py-2 text-xs font-medium transition ${
                    tab === t.id ? 'border-hairline-strong text-tone-ok' : 'border-transparent text-muted hover:text-ink'
                  }`}
                >
                  <Icon className="h-3.5 w-3.5" /> {t.label}
                </button>
              )
            })}
          </div>
        </div>

        <div className="min-h-0 flex-1 overflow-y-auto">
          {tab === 'overview' && <OverviewTab s={s} actions={actions} onOpenLogs={() => setTab('logs')} />}
          {tab === 'processes' && <ProcessesTab s={s} />}
          {tab === 'logs' && <LogsTab s={s} />}
          {tab === 'config' && <ConfigTab s={s} onUnsaved={setUnsaved} />}
          {tab === 'metrics' && <MetricsTab s={s} />}
        </div>
      </div>
    </div>
  )
}

function Row({ k, v, mono }: { k: string; v: React.ReactNode; mono?: boolean }) {
  return (
    <div className="grid grid-cols-1 gap-1 py-1.5 text-xs sm:grid-cols-[120px_1fr] sm:gap-3">
      <div className="text-muted">{k}</div>
      <div className={`min-w-0 break-all text-ink ${mono ? 'font-mono text-[12px]' : ''}`}>{v || '—'}</div>
    </div>
  )
}

function OverviewTab({ s, actions, onOpenLogs }: { s: LocalSnapshot; actions: LocalActions; onOpenLogs: () => void }) {
  const [inspect, setInspect] = useState<any>(null)
  const [showInspect, setShowInspect] = useState(false)
  const loadInspect = async () => {
    setShowInspect(true)
    if (!inspect) setInspect(await api(`/api/local/services/${s.id}/inspect`).catch((e) => ({ error: e.message })))
  }
  const st = s.status
  const m = s.spec.match
  return (
    <div className="space-y-5 p-5">
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <Stat label="CPU" value={st.state === 'running' ? formatCPU(s.usage.cpu) : '—'} />
        <Stat label="内存" value={s.usage.rss ? `${formatBytes(s.usage.rss)}` : '—'} sub={s.usage.rss ? `${s.usage.mem_pct.toFixed(1)}%` : ''} />
        <Stat label="进程 / 线程" value={s.usage.procs ? `${s.usage.procs} / ${s.usage.threads}` : '—'} />
        <Stat label="运行时长" value={st.state === 'running' ? formatDuration(st.since) : '—'} />
      </div>
      <ServiceAboutPanel s={s} onOpenLogs={onOpenLogs} />
      <div className="text-[11px] font-semibold uppercase tracking-wide text-muted">纳管信息</div>
      <div className="ui-card divide-y divide-hairline-soft px-4 py-2">
        <Row k="主进程 PID" v={st.main_pid} mono />
        <Row k="监听端口" v={s.usage.ports.length ? s.usage.ports.map((p) => `:${p}`).join('  ') : ''} mono />
        {s.kind === 'process' ? <Row k="开机启动" v={s.spec.autostart ? '随 Dashbord 启动' : '否'} /> : <Row k="开机自启" v={st.enabled} />}
        {s.project_id && (
          <Row
            k="所属项目"
            v={
              <button type="button" className="text-tone-info hover:underline" onClick={() => actions.openProject(s.project_id!)}>
                {actions.projectName(s.project_id) || '打开项目'}
              </button>
            }
          />
        )}
        {st.exit_code !== undefined && <Row k="上次退出码" v={String(st.exit_code)} mono />}
        {st.detail && <Row k="说明" v={st.detail} />}
        {s.ref && <Row k="服务标识" v={s.ref} mono />}
        {s.spec.build && <Row k="构建命令" v={s.spec.build} mono />}
        {s.spec.command && <Row k="启动命令" v={s.spec.command} mono />}
        {s.spec.cwd && <Row k="工作目录" v={s.spec.cwd} mono />}
        {s.spec.restart && <Row k="重启策略" v={{ never: '不自动重启', 'on-failure': '异常退出时重启', always: '总是重启' }[s.spec.restart] || s.spec.restart} />}
        {m && (m.pid || m.name || m.port || m.cmdline_regex) && (
          <Row k="匹配条件" v={[m.name && `name=${m.name}`, m.port && `port=${m.port}`, m.pid && `pid=${m.pid}`, m.cmdline_regex && `cmdline~/${m.cmdline_regex}/`].filter(Boolean).join('  ')} mono />
        )}
        {s.env_vars.length > 0 && <Row k="环境变量" v={s.env_vars.map((e) => e.key).join(', ')} mono />}
        <Row k="分组" v={s.group_name} />
        {s.notes && <Row k="备注" v={s.notes} />}
        <Row k="最近检测" v={formatTime(s.checked_at)} />
      </div>
      <div className="flex flex-wrap gap-2">
        <button onClick={() => actions.openEdit(s)} className={btnSecondary}>
          编辑纳管信息
        </button>
        {(s.kind === 'systemd' || s.kind === 'launchd' || s.kind === 'docker') && (
          <>
            <button onClick={() => actions.control(s, 'enable')} className={btnSecondary}>
              设为开机自启
            </button>
            <button onClick={() => actions.control(s, 'disable')} className={btnSecondary}>
              取消开机自启
            </button>
          </>
        )}
        {s.kind === 'process' && s.spec.build && (
          <button onClick={() => actions.rebuild(s)} disabled={Boolean(actions.busy[s.id])} className={btnSecondary}>
            {actions.busy[s.id] === 'rebuild' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Hammer className="h-3.5 w-3.5" />} 重新构建并重启
          </button>
        )}
        {s.kind === 'process' && (
          <button onClick={() => actions.setAutostart(s, !s.spec.autostart)} className={btnSecondary}>
            {s.spec.autostart ? '取消开机启动' : '开机启动（随 Dashbord）'}
          </button>
        )}
        {s.kind === 'docker' && (
          <button onClick={loadInspect} className={btnSecondary}>
            查看 inspect
          </button>
        )}
        <button onClick={() => actions.remove(s)} className={`${btnSecondary} text-tone-error`}>
          <Trash2 className="h-3.5 w-3.5" /> 移除纳管
        </button>
      </div>
      {showInspect && (
        <pre className="max-h-96 overflow-auto rounded-lg border border-hairline-soft bg-surface p-3 font-mono text-[11px] text-body">
          {inspect ? JSON.stringify(inspect, null, 2) : '加载中…'}
        </pre>
      )}
    </div>
  )
}

function Stat({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="ui-card p-3">
      <div className="text-[12px] text-muted">{label}</div>
      <div className="mt-1 font-mono text-base font-semibold tabular-nums text-ink">{value}</div>
      {sub && <div className="font-mono text-[11px] text-muted">{sub}</div>}
    </div>
  )
}

function ProcessesTab({ s }: { s: LocalSnapshot }) {
  const { notify, confirm } = useShell()
  const [procs, setProcs] = useState<LocalProcInfo[] | null>(null)
  const [err, setErr] = useState('')
  const load = useCallback(async () => {
    try {
      setProcs(await api<LocalProcInfo[]>(`/api/local/services/${s.id}/processes`))
      setErr('')
    } catch (e: any) {
      setErr(e.message)
    }
  }, [s.id])
  useEffect(() => {
    return startPolling(load, 4000)
  }, [load])

  // Order as a tree: roots first, children indented beneath their parent.
  const rows = useMemo(() => {
    if (!procs) return []
    const byPid = new Map(procs.map((p) => [p.pid, p]))
    const out: { p: LocalProcInfo; depth: number }[] = []
    const visit = (p: LocalProcInfo, depth: number) => {
      out.push({ p, depth })
      for (const c of p.children || []) {
        const child = byPid.get(c)
        if (child) visit(child, depth + 1)
      }
    }
    procs.filter((p) => !byPid.has(p.ppid)).forEach((p) => visit(p, 0))
    return out
  }, [procs])

  const signal = (p: LocalProcInfo, sig: 'TERM' | 'KILL' | 'HUP') => {
    confirm({
      title: `向进程 ${p.pid} 发送 SIG${sig}`,
      description: `${p.name} · ${p.cmdline.slice(0, 160)}`,
      danger: sig !== 'HUP',
      confirmLabel: `发送 SIG${sig}`,
      onConfirm: async () => {
        try {
          await api(`/api/local/services/${s.id}/processes/${p.pid}/signal`, { method: 'POST', body: JSON.stringify({ signal: sig }) })
          notify(`已发送 SIG${sig} → ${p.pid}`)
          setTimeout(load, 600)
        } catch (e: any) {
          notify(e.message, true)
        }
      },
    })
  }

  return (
    <div className="p-5">
      {err && <div className="mb-3 text-xs text-tone-error">{err}</div>}
      {procs && procs.length === 0 ? (
        <div className="py-14 text-center text-xs text-muted">服务当前没有运行中的进程</div>
      ) : (
        <div className="ui-card overflow-x-auto">
          <table className="ui-table min-w-[760px]">
            <thead>
              <tr>
                <th>PID</th>
                <th>进程</th>
                <th>用户</th>
                <th className="text-right">CPU</th>
                <th className="text-right">内存</th>
                <th className="text-right">线程/FD</th>
                <th>端口</th>
                <th className="text-right">信号</th>
              </tr>
            </thead>
            <tbody>
              {!procs ? (
                <tr>
                  <td colSpan={8} className="py-10 text-center text-muted">
                    <Loader2 className="mx-auto h-4 w-4 animate-spin" />
                  </td>
                </tr>
              ) : (
                rows.map(({ p, depth }) => (
                  <tr key={p.pid}>
                    <td className="font-mono text-body">{p.pid}</td>
                    <td className="max-w-[300px]">
                      <div className="flex items-center" style={{ paddingLeft: depth * 14 }}>
                        {depth > 0 && <span className="mr-1 text-muted-soft">└</span>}
                        <span className="font-medium text-ink">{p.name}</span>
                        <span className="ml-1.5 text-[11px] text-muted">{p.status}</span>
                      </div>
                      <div className="truncate font-mono text-[11px] text-muted" style={{ paddingLeft: depth * 14 }} title={p.cmdline}>
                        {p.cmdline}
                      </div>
                    </td>
                    <td className="text-muted">{p.user}</td>
                    <td className="text-right font-mono tabular-nums">{formatCPU(p.cpu)}</td>
                    <td className="text-right font-mono tabular-nums">{formatBytes(p.rss)}</td>
                    <td className="text-right font-mono tabular-nums text-muted">
                      {p.threads}/{p.fds || '—'}
                    </td>
                    <td className="font-mono text-[12px] text-body">{p.ports.length ? p.ports.map((x) => `:${x}`).join(' ') : '—'}</td>
                    <td>
                      <div className="flex justify-end gap-1">
                        {(['HUP', 'TERM', 'KILL'] as const).map((sig) => (
                          <button
                            key={sig}
                            onClick={() => signal(p, sig)}
                            className={`rounded px-1.5 py-0.5 font-mono text-[11px] ${
                              sig === 'KILL' ? 'bg-tone-error-soft text-tone-error hover:opacity-90/25' : 'bg-surface-strong text-body hover:bg-surface-strong'
                            }`}
                          >
                            {sig}
                          </button>
                        ))}
                      </div>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}

function LogsTab({ s }: { s: LocalSnapshot }) {
  const [lines, setLines] = useState<{ t: string; text: string }[]>([])
  const [filter, setFilter] = useState('')
  const [paused, setPaused] = useState(false)
  const [status, setStatus] = useState<'connecting' | 'streaming' | 'closed'>('connecting')
  const [nonce, setNonce] = useState(0)
  const bottomRef = useRef<HTMLDivElement | null>(null)
  const pausedRef = useRef(false)
  pausedRef.current = paused

  useEffect(() => {
    setLines([])
    setStatus('connecting')
    const ws = new WebSocket(wsUrl(`/api/local/services/${s.id}/ws/logs?n=300`))
    ws.onopen = () => setStatus('streaming')
    ws.onmessage = (ev) => {
      try {
        const msg = JSON.parse(ev.data)
        setLines((prev) => {
          const next = [...prev, { t: msg.type, text: msg.message }]
          return next.length > 2000 ? next.slice(-2000) : next
        })
      } catch {
        // ignore
      }
    }
    ws.onclose = () => setStatus('closed')
    return () => ws.close()
  }, [s.id, nonce])

  useEffect(() => {
    if (!pausedRef.current) bottomRef.current?.scrollIntoView({ behavior: 'auto' })
  }, [lines])

  const q = filter.trim().toLowerCase()
  const visible = q ? lines.filter((l) => l.text.toLowerCase().includes(q)) : lines

  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center gap-2 border-b border-hairline-soft px-5 py-2.5">
        <div className="relative flex-1">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted" />
          <input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="过滤日志…" className="ui-input-sm w-full pl-8" />
        </div>
        <span className={`text-[11px] ${status === 'streaming' ? 'text-tone-ok' : 'text-muted'}`}>
          {status === 'streaming' ? '● 实时' : status === 'connecting' ? '连接中…' : '已断开'}
        </span>
        <button onClick={() => setPaused((p) => !p)} title={paused ? '继续滚动' : '暂停滚动'} className={btnIcon}>
          {paused ? <Play className="h-3.5 w-3.5" /> : <Pause className="h-3.5 w-3.5" />}
        </button>
        <button onClick={() => setNonce((n) => n + 1)} title="重新连接" className={btnIcon}>
          <RefreshCw className="h-3.5 w-3.5" />
        </button>
        <button onClick={() => setLines([])} title="清屏" className={btnIcon}>
          <Trash2 className="h-3.5 w-3.5" />
        </button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto ui-code px-5 py-3 font-mono text-[12px] leading-relaxed">
        {visible.map((l, i) => (
          <div
            key={i}
            className={`whitespace-pre-wrap break-all ${l.t === 'error' ? 'text-tone-error' : l.t === 'info' ? 'text-tone-ok' : 'text-body'}`}
          >
            {l.text}
          </div>
        ))}
        <div ref={bottomRef} />
      </div>
    </div>
  )
}

function ConfigTab({ s, onUnsaved }: { s: LocalSnapshot; onUnsaved: (path: string | null) => void }) {
  const { notify, confirm } = useShell()
  const [files, setFiles] = useState<LocalConfigFile[] | null>(null)
  const [current, setCurrent] = useState<LocalConfigFile | null>(null)
  const [content, setContent] = useState('')
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [err, setErr] = useState('')
  const dirty = current !== null && content !== (current.content ?? '')
  useEffect(() => onUnsaved(dirty && current ? current.path : null), [dirty, current, onUnsaved])
  useEffect(() => () => onUnsaved(null), [onUnsaved])

  const [sniffing, setSniffing] = useState(false)
  const loadList = useCallback(async () => {
    setSniffing(true)
    try {
      setFiles(await api<LocalConfigFile[]>(`/api/local/services/${s.id}/config`))
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setSniffing(false)
    }
  }, [s.id])
  useEffect(() => {
    loadList()
  }, [loadList])

  const open = async (path: string) => {
    setLoading(true)
    setErr('')
    try {
      const f = await api<LocalConfigFile>(`/api/local/services/${s.id}/config/file?path=${encodeURIComponent(path)}`)
      setCurrent(f)
      setContent(f.content ?? '')
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setLoading(false)
    }
  }

  // Open the file the service is actually using as soon as the list arrives.
  const autoOpened = useRef(false)
  useEffect(() => {
    if (autoOpened.current || !files || current) return
    autoOpened.current = true
    const first = files.find((f) => f.in_use) ?? (files.length === 1 ? files[0] : undefined)
    if (first) open(first.path)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [files])

  const choose = (path: string) => {
    if (dirty) {
      confirm({ title: '放弃未保存的修改？', description: current?.path || '', confirmLabel: '放弃并切换', danger: true, onConfirm: () => open(path) })
    } else open(path)
  }

  const save = async () => {
    if (!current) return
    setSaving(true)
    setErr('')
    try {
      const res = await api<{ file: LocalConfigFile; note: string }>(`/api/local/services/${s.id}/config/file`, {
        method: 'PUT',
        body: JSON.stringify({ path: current.path, content, mtime: current.mtime }),
      })
      setCurrent({ ...res.file, content })
      notify(res.note || '已保存')
      loadList()
    } catch (e: any) {
      setErr(e.message)
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="flex h-full min-h-0 flex-col md:flex-row">
      <div className="max-h-[28dvh] w-full shrink-0 overflow-y-auto border-b border-hairline-soft p-3 md:max-h-none md:w-64 md:border-b-0 md:border-r">
        <div className="mb-2 flex items-center justify-between">
          <span className="text-[11px] font-semibold uppercase tracking-wide text-muted">配置文件</span>
          <button
            type="button"
            onClick={loadList}
            disabled={sniffing}
            title="重新从运行中的进程嗅探配置文件"
            className="flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted hover:bg-surface-strong hover:text-ink disabled:opacity-50"
          >
            <RefreshCw className={`h-3 w-3 ${sniffing ? 'animate-spin' : ''}`} />
            重新嗅探
          </button>
        </div>
        {!files ? (
          <Loader2 className="mx-auto mt-6 h-4 w-4 animate-spin text-muted" />
        ) : files.length === 0 ? (
          <div className="text-[12px] leading-relaxed text-muted">
            没有嗅探到配置文件：已检查启动参数、打开的文件、环境变量和常见默认路径。可以在「编辑纳管信息」中手动登记配置文件路径。
          </div>
        ) : (
          files.map((f) => (
            <button
              key={f.path}
              onClick={() => choose(f.path)}
              className={`mb-1 block w-full rounded-lg px-2.5 py-2 text-left transition ${
                current?.path === f.path ? 'bg-tone-ok-soft ring-1 ring-inset ring-hairline' : 'hover:bg-surface-strong'
              }`}
            >
              <div className="truncate font-mono text-[12px] text-ink" title={f.path}>
                {f.path.split('/').pop()}
              </div>
              <div className="truncate font-mono text-[10px] text-muted">{f.path}</div>
              {f.reason && (
                <div className="truncate text-[10px] text-muted" title={f.reason}>
                  {f.reason}
                </div>
              )}
              <div className="mt-0.5 flex flex-wrap gap-1 text-[10px]">
                {f.in_use && (
                  <span className="rounded bg-tone-ok-soft px-1 text-tone-ok">{s.status.state === 'running' ? '正在使用' : '启动时使用'}</span>
                )}
                <span className="rounded bg-surface-strong px-1 text-muted">{configSourceLabel(f)}</span>
                {!f.exists && !f.need_sudo && <span className="rounded bg-tone-warn-soft px-1 text-tone-warn">新文件</span>}
                {f.need_sudo && <span className="rounded bg-tone-info-soft px-1 text-tone-info">需 sudo</span>}
              </div>
            </button>
          ))
        )}
      </div>
      <div className="flex min-w-0 flex-1 flex-col">
        {err && <div className="border-b border-hairline bg-tone-error-soft px-4 py-2 text-xs text-tone-error">{err}</div>}
        {!current ? (
          <div className="flex flex-1 items-center justify-center text-xs text-muted">{loading ? <Loader2 className="h-4 w-4 animate-spin" /> : '选择左侧的配置文件进行查看或编辑'}</div>
        ) : (
          <>
            <div className="flex items-center justify-between gap-2 border-b border-hairline-soft px-4 py-2">
              <div className="min-w-0 truncate font-mono text-[12px] text-body">
                {current.path} {dirty && <span className="text-tone-warn">· 未保存</span>}
              </div>
              <div className="flex shrink-0 gap-1.5">
                <button disabled={!dirty} onClick={() => setContent(current.content ?? '')} className={btnSecondary}>
                  还原
                </button>
                <button disabled={!dirty || saving} onClick={save} className={btnPrimary}>
                  {saving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />} 保存
                </button>
              </div>
            </div>
            <textarea
              value={content}
              onChange={(e) => setContent(e.target.value)}
              onKeyDown={(e) => {
                if ((e.metaKey || e.ctrlKey) && e.key === 's') {
                  e.preventDefault()
                  if (dirty && !saving) save()
                }
              }}
              spellCheck={false}
              className="min-h-0 flex-1 resize-none bg-surface p-4 font-mono text-[12px] leading-relaxed text-ink focus:outline-none"
            />
            <div className="border-t border-hairline-soft px-4 py-1.5 text-[11px] text-muted">
              保存前会在同目录生成 .dashbord.bak.&lt;时间&gt; 备份（保留最近 5 份）；文件在打开后被他人修改时会拒绝覆盖。{modKey}+S 保存。
            </div>
          </>
        )}
      </div>
    </div>
  )
}

function MetricsTab({ s }: { s: LocalSnapshot }) {
  const [points, setPoints] = useState<MetricPoint[]>([])
  useEffect(() => {
    const load = () =>
      api<{ points: MetricPoint[] }>(`/api/local/services/${s.id}/metrics`)
        .then((r) => setPoints(r.points))
        .catch(() => {})
    return startPolling(load, 5000)
  }, [s.id])

  const cpu = points.map((p) => p.cpu)
  const rss = points.map((p) => p.rss)
  const span = points.length > 1 ? Math.round((points[points.length - 1].t - points[0].t) / 60000) : 0
  const peak = (arr: number[]) => (arr.length ? Math.max(...arr) : 0)
  const avg = (arr: number[]) => (arr.length ? arr.reduce((a, b) => a + b, 0) / arr.length : 0)

  return (
    <div className="space-y-4 p-5">
      <div className="text-[12px] text-muted">
        最近 {span || '<1'} 分钟 · {points.length} 个采样点（面板内存中保留 1 小时，重启后清空）
      </div>
      <div className="ui-card p-4">
        <div className="flex items-baseline justify-between text-xs">
          <span className="text-muted">CPU</span>
          <span className="font-mono text-body">
            当前 {formatCPU(cpu[cpu.length - 1] ?? 0)} · 均值 {formatCPU(avg(cpu))} · 峰值 {formatCPU(peak(cpu))}
          </span>
        </div>
        <Sparkline values={cpu} className="mt-3 h-28 w-full" />
      </div>
      <div className="ui-card p-4">
        <div className="flex items-baseline justify-between text-xs">
          <span className="text-muted">内存 (RSS)</span>
          <span className="font-mono text-body">
            当前 {formatBytes(rss[rss.length - 1] ?? 0)} · 峰值 {formatBytes(peak(rss))}
          </span>
        </div>
        <Sparkline values={rss} className="mt-3 h-28 w-full" stroke="stroke-violet-400" fill="fill-violet-400/10" />
      </div>
    </div>
  )
}

function configSourceLabel(f: LocalConfigFile): string {
  if (f.source === 'user') return '手动登记'
  if (f.source === 'auto') return '服务定义'
  switch (f.via) {
    case 'open':
      return '已打开'
    case 'args':
      return '启动参数'
    case 'env':
      return '环境变量'
    case 'env-file':
      return 'EnvironmentFile'
    case 'mount':
      return '容器挂载'
    case 'default':
      return '默认路径'
  }
  return '自动识别'
}
