import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Loader2, Play, RefreshCw, RotateCw, ScrollText, Square, X } from 'lucide-react'
import { api, formatBytes } from '../../../api'
import type { ConfirmState } from '../../../components/ConfirmModal'
import type { Host, OpsSnapshot } from '../../../types'
import { Pill, SearchField, Segmented, Tag } from '../../../ui/kit'

type OpsSubTab = 'ports' | 'processes' | 'containers' | 'services'

export function OpsTab({
  host,
  onRequestConfirm,
  onNotify,
}: {
  host: Host
  onRequestConfirm: (s: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [snap, setSnap] = useState<OpsSnapshot | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [subTab, setSubTab] = useState<OpsSubTab>('ports')
  const [search, setSearch] = useState('')
  const [busyTarget, setBusyTarget] = useState<string | null>(null)

  // Inline log viewer (expanded directly below the active container/service row)
  const [logTarget, setLogTarget] = useState<{ kind: string; name: string } | null>(null)
  const [logLines, setLogLines] = useState(150)
  const [logContent, setLogContent] = useState('')
  const [logLoading, setLogLoading] = useState(false)
  const logReqIdRef = useRef(0)

  const loadSnapshot = useCallback(async () => {
    setLoading(true)
    setError('')
    try {
      const data = await api<OpsSnapshot>(`/api/hosts/${host.id}/ops/snapshot`)
      setSnap(data)
    } catch (e: any) {
      setError(e.message || '拉取运维速览失败')
    } finally {
      setLoading(false)
    }
  }, [host.id])

  useEffect(() => {
    loadSnapshot()
  }, [loadSnapshot])

  const loadLogs = useCallback(
    async (kind: string, name: string, lines: number) => {
      const reqId = ++logReqIdRef.current
      setLogTarget({ kind, name })
      setLogLoading(true)
      try {
        const q = new URLSearchParams({ kind, target: name, lines: String(lines) })
        const res = await api<{ content: string }>(`/api/hosts/${host.id}/ops/logs?${q.toString()}`)
        if (logReqIdRef.current !== reqId) return
        setLogContent(res.content || '（暂无日志输出）')
      } catch (e: any) {
        if (logReqIdRef.current !== reqId) return
        setLogContent(`[读取日志失败] ${e.message}`)
      } finally {
        if (logReqIdRef.current === reqId) {
          setLogLoading(false)
        }
      }
    },
    [host.id],
  )

  const closeLogs = useCallback(() => {
    logReqIdRef.current += 1
    setLogTarget(null)
    setLogLoading(false)
  }, [])

  const toggleLogs = useCallback(
    (kind: string, name: string) => {
      if (logTarget && logTarget.kind === kind && logTarget.name === name) {
        closeLogs()
        return
      }
      loadLogs(kind, name, logLines)
    },
    [logTarget, logLines, closeLogs, loadLogs],
  )

  const renderInlineLogRow = (colSpan: number) => {
    if (!logTarget) return null
    return (
      <tr className="!bg-surface hover:!bg-surface">
        <td colSpan={colSpan} className="!p-0">
          <div className="border-t border-hairline-soft bg-surface">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-canvas/60 px-4 py-2">
              <span className="flex items-center gap-1.5 text-[12px] font-medium text-ink">
                <ScrollText className="h-3.5 w-3.5 text-muted" />
                <span>
                  日志 · <span className="font-mono">{logTarget.name}</span>
                </span>
              </span>
              <div className="flex items-center gap-1.5">
                <select
                  value={logLines}
                  onChange={(e) => {
                    const n = Number(e.target.value)
                    setLogLines(n)
                    loadLogs(logTarget.kind, logTarget.name, n)
                  }}
                  className="ui-input h-7 w-24 py-0 text-[12px]"
                >
                  <option value={100}>100 行</option>
                  <option value={150}>150 行</option>
                  <option value={300}>300 行</option>
                  <option value={500}>500 行</option>
                </select>
                <button
                  type="button"
                  disabled={logLoading}
                  onClick={() => loadLogs(logTarget.kind, logTarget.name, logLines)}
                  className="ui-btn h-7 px-2 text-[12px]"
                >
                  <RefreshCw className={`h-3 w-3 ${logLoading ? 'animate-spin' : ''}`} /> 刷新
                </button>
                <button
                  type="button"
                  onClick={closeLogs}
                  className="ui-icon-btn h-7 w-7"
                  aria-label="收起日志"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
            <pre className="max-h-72 overflow-auto bg-surface p-4 font-mono text-[12px] leading-relaxed text-body whitespace-pre-wrap break-all">
              {logLoading ? '正在拉取日志…' : logContent}
            </pre>
          </div>
        </td>
      </tr>
    )
  }

  const controlTarget = (kind: string, name: string, action: 'start' | 'stop' | 'restart') => {
    const run = async () => {
      const key = `${kind}:${name}:${action}`
      setBusyTarget(key)
      try {
        await api(`/api/hosts/${host.id}/ops/service`, {
          method: 'POST',
          body: JSON.stringify({ kind, name, action }),
        })
        onNotify(`已对 ${name} 执行 ${action}`)
        loadSnapshot()
      } catch (e: any) {
        onNotify(e.message || '执行失败', true)
      } finally {
        setBusyTarget(null)
      }
    }
    if (action === 'stop') {
      onRequestConfirm({
        title: `停止 ${kind === 'docker' ? '容器' : '服务'} · ${name}`,
        description: `确定停止 ${host.name} 上的「${name}」吗？停止后相关业务可能暂时中断。`,
        confirmLabel: '确认停止',
        danger: true,
        onConfirm: run,
      })
    } else {
      run()
    }
  }

  const q = search.trim().toLowerCase()
  const filteredPorts = useMemo(
    () =>
      (snap?.ports || []).filter(
        (p) => !q || `${p.proto} ${p.address}:${p.port} ${p.process} ${p.pid}`.toLowerCase().includes(q),
      ),
    [snap, q],
  )
  const filteredProcs = useMemo(
    () =>
      (snap?.processes || []).filter(
        (p) => !q || `${p.pid} ${p.user} ${p.command}`.toLowerCase().includes(q),
      ),
    [snap, q],
  )
  const filteredContainers = useMemo(
    () =>
      (snap?.containers || []).filter(
        (c) => !q || `${c.name} ${c.image} ${c.state} ${c.ports}`.toLowerCase().includes(q),
      ),
    [snap, q],
  )
  const filteredServices = useMemo(
    () =>
      (snap?.services || []).filter(
        (s) => !q || `${s.name} ${s.active_state} ${s.sub_state} ${s.description}`.toLowerCase().includes(q),
      ),
    [snap, q],
  )

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Segmented<OpsSubTab>
          value={subTab}
          onChange={setSubTab}
          options={[
            { value: 'ports', label: '端口监听', count: snap?.ports.length ?? 0 },
            { value: 'processes', label: '进程 Top', count: snap?.processes.length ?? 0 },
            { value: 'containers', label: 'Docker 容器', count: snap?.containers.length ?? 0 },
            { value: 'services', label: '系统服务', count: snap?.services.length ?? 0 },
          ]}
        />
        <div className="flex flex-wrap items-center gap-2">
          <SearchField value={search} onChange={setSearch} placeholder="搜索端口、进程、容器或服务" className="w-full sm:w-56" />
          <button type="button" disabled={loading} onClick={loadSnapshot} className="ui-btn h-8">
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新
          </button>
        </div>
      </div>

      {snap?.meta && (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[12px] text-muted">
          {snap.meta.load_avg && (
            <span>
              负载：<span className="font-mono text-ink">{snap.meta.load_avg}</span>
            </span>
          )}
          {snap.meta.uptime && <span>运行时间：{snap.meta.uptime}</span>}
          {!snap.meta.sudo_used && (
            <span className="text-tone-warn">当前以普通用户采样，部分进程名或 Docker 容器可能需要配置 sudo 密码</span>
          )}
        </div>
      )}

      {error && (
        <div className="rounded-xl border border-hairline border-l-[3px] border-l-tone-error bg-canvas px-4 py-3 text-[13px] text-tone-error">
          {error}
        </div>
      )}

      {loading && !snap ? (
        <div className="ui-card flex items-center justify-center gap-2 py-16 text-[13px] text-muted">
          <Loader2 className="h-4 w-4 animate-spin" /> 正在通过 SSH 采样运维快照…
        </div>
      ) : (
        <div className="ui-card overflow-hidden">
          {subTab === 'ports' && (
            <div className="overflow-x-auto">
              <table className="ui-table">
                <thead>
                  <tr>
                    <th className="w-20">协议</th>
                    <th>监听地址</th>
                    <th className="w-24">端口</th>
                    <th>进程</th>
                    <th className="w-24">PID</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredPorts.length === 0 ? (
                    <tr>
                      <td colSpan={5} className="py-10 text-center text-[13px] text-muted">
                        暂无匹配的监听端口
                      </td>
                    </tr>
                  ) : (
                    filteredPorts.map((p, idx) => (
                      <tr key={`${p.proto}-${p.address}-${p.port}-${p.pid}-${idx}`}>
                        <td>
                          <Tag>{p.proto.toUpperCase()}</Tag>
                        </td>
                        <td className="font-mono text-[12.5px] text-body">{p.address || '*'}</td>
                        <td className="font-mono font-semibold text-ink">{p.port}</td>
                        <td className="font-mono text-[12.5px] text-ink">{p.process || '—'}</td>
                        <td className="font-mono text-[12px] text-muted">{p.pid || '—'}</td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          )}

          {subTab === 'processes' && (
            <div className="overflow-x-auto">
              <table className="ui-table">
                <thead>
                  <tr>
                    <th className="w-20">PID</th>
                    <th className="w-24">用户</th>
                    <th className="w-20">CPU</th>
                    <th className="w-20">内存</th>
                    <th className="w-24">RSS</th>
                    <th>命令行</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredProcs.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="py-10 text-center text-[13px] text-muted">
                        暂无匹配的进程
                      </td>
                    </tr>
                  ) : (
                    filteredProcs.map((p) => (
                      <tr key={p.pid}>
                        <td className="font-mono text-[12px] text-muted">{p.pid}</td>
                        <td className="text-[12.5px] text-body">{p.user}</td>
                        <td className={`font-mono text-[12.5px] tabular-nums ${p.cpu >= 50 ? 'font-semibold text-tone-warn' : 'text-ink'}`}>
                          {p.cpu.toFixed(1)}%
                        </td>
                        <td className="font-mono text-[12.5px] tabular-nums text-body">{p.mem.toFixed(1)}%</td>
                        <td className="font-mono text-[12px] tabular-nums text-muted">{formatBytes(p.rss_kb * 1024)}</td>
                        <td className="max-w-md truncate font-mono text-[12px] text-body" title={p.command}>
                          {p.command}
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          )}

          {subTab === 'containers' && (
            <div className="overflow-x-auto">
              <table className="ui-table">
                <thead>
                  <tr>
                    <th>容器</th>
                    <th>镜像</th>
                    <th>状态</th>
                    <th>端口</th>
                    <th className="w-px text-right">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredContainers.length === 0 ? (
                    <tr>
                      <td colSpan={5} className="py-10 text-center text-[13px] text-muted">
                        {snap?.meta.has_docker ? '暂无匹配的 Docker 容器' : '目标机未检测到 Docker'}
                      </td>
                    </tr>
                  ) : (
                    filteredContainers.map((c) => {
                      const running = c.state.toLowerCase() === 'running'
                      const isLogOpen = logTarget?.kind === 'docker' && logTarget.name === c.name
                      return (
                        <Fragment key={c.id || c.name}>
                          <tr>
                            <td>
                              <div className="font-medium text-ink">{c.name}</div>
                              <div className="font-mono text-[11px] text-muted">{c.id}</div>
                            </td>
                            <td className="max-w-[200px] truncate font-mono text-[12px] text-body" title={c.image}>
                              {c.image}
                            </td>
                            <td>
                              <Pill tone={running ? 'ok' : c.state === 'restarting' ? 'warn' : 'neutral'} dot>
                                {c.state}
                              </Pill>
                              <div className="mt-0.5 text-[11.5px] text-muted">{c.status}</div>
                            </td>
                            <td className="max-w-[180px] truncate font-mono text-[11.5px] text-muted" title={c.ports}>
                              {c.ports || '—'}
                            </td>
                            <td>
                              <div className="flex items-center justify-end gap-1">
                                {running ? (
                                  <>
                                    <button
                                      type="button"
                                      disabled={busyTarget !== null}
                                      onClick={() => controlTarget('docker', c.name, 'restart')}
                                      className="ui-icon-btn h-7 w-7"
                                      title="重启容器"
                                    >
                                      <RotateCw className="h-3.5 w-3.5" />
                                    </button>
                                    <button
                                      type="button"
                                      disabled={busyTarget !== null}
                                      onClick={() => controlTarget('docker', c.name, 'stop')}
                                      className="ui-icon-btn h-7 w-7 hover:!text-tone-error"
                                      title="停止容器"
                                    >
                                      <Square className="h-3.5 w-3.5" />
                                    </button>
                                  </>
                                ) : (
                                  <button
                                    type="button"
                                    disabled={busyTarget !== null}
                                    onClick={() => controlTarget('docker', c.name, 'start')}
                                    className="ui-icon-btn h-7 w-7 hover:!text-tone-ok"
                                    title="启动容器"
                                  >
                                    <Play className="h-3.5 w-3.5" />
                                  </button>
                                )}
                                <button
                                  type="button"
                                  aria-expanded={isLogOpen}
                                  onClick={() => toggleLogs('docker', c.name)}
                                  className={`ui-btn h-7 px-2 text-[12px] ${
                                    isLogOpen ? '!border-primary/40 !bg-primary-soft !text-primary-ink' : ''
                                  }`}
                                >
                                  <ScrollText className="h-3 w-3" /> 日志
                                </button>
                              </div>
                            </td>
                          </tr>
                          {isLogOpen && renderInlineLogRow(5)}
                        </Fragment>
                      )
                    })
                  )}
                </tbody>
              </table>
            </div>
          )}

          {subTab === 'services' && (
            <div className="overflow-x-auto">
              <table className="ui-table">
                <thead>
                  <tr>
                    <th>服务单元</th>
                    <th>状态</th>
                    <th>说明</th>
                    <th className="w-px text-right">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredServices.length === 0 ? (
                    <tr>
                      <td colSpan={4} className="py-10 text-center text-[13px] text-muted">
                        暂无匹配的系统服务
                      </td>
                    </tr>
                  ) : (
                    filteredServices.map((s) => {
                      const active = s.active_state === 'active'
                      const failed = s.active_state === 'failed'
                      const svcKind = s.kind || 'systemd'
                      const isLogOpen = logTarget?.kind === svcKind && logTarget.name === s.name
                      return (
                        <Fragment key={`${s.kind}-${s.name}`}>
                          <tr>
                            <td className="font-mono text-[12.5px] font-medium text-ink">{s.name}</td>
                            <td>
                              <Pill tone={failed ? 'error' : active ? 'ok' : 'neutral'} dot>
                                {s.active_state}
                                {s.sub_state ? ` (${s.sub_state})` : ''}
                              </Pill>
                            </td>
                            <td className="max-w-xs truncate text-[12px] text-muted" title={s.description}>
                              {s.description || '—'}
                            </td>
                            <td>
                              <div className="flex items-center justify-end gap-1">
                                {active ? (
                                  <>
                                    <button
                                      type="button"
                                      disabled={busyTarget !== null}
                                      onClick={() => controlTarget(svcKind, s.name, 'restart')}
                                      className="ui-icon-btn h-7 w-7"
                                      title="重启服务"
                                    >
                                      <RotateCw className="h-3.5 w-3.5" />
                                    </button>
                                    <button
                                      type="button"
                                      disabled={busyTarget !== null}
                                      onClick={() => controlTarget(svcKind, s.name, 'stop')}
                                      className="ui-icon-btn h-7 w-7 hover:!text-tone-error"
                                      title="停止服务"
                                    >
                                      <Square className="h-3.5 w-3.5" />
                                    </button>
                                  </>
                                ) : (
                                  <button
                                    type="button"
                                    disabled={busyTarget !== null}
                                    onClick={() => controlTarget(svcKind, s.name, 'start')}
                                    className="ui-icon-btn h-7 w-7 hover:!text-tone-ok"
                                    title="启动服务"
                                  >
                                    <Play className="h-3.5 w-3.5" />
                                  </button>
                                )}
                                <button
                                  type="button"
                                  aria-expanded={isLogOpen}
                                  onClick={() => toggleLogs(svcKind, s.name)}
                                  className={`ui-btn h-7 px-2 text-[12px] ${
                                    isLogOpen ? '!border-primary/40 !bg-primary-soft !text-primary-ink' : ''
                                  }`}
                                >
                                  <ScrollText className="h-3 w-3" /> 日志
                                </button>
                              </div>
                            </td>
                          </tr>
                          {isLogOpen && renderInlineLogRow(4)}
                        </Fragment>
                      )
                    })
                  )}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}
    </div>
  )
}

/* =========================== Tab 2: SFTP File Manager =========================== */
