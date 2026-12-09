import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  Activity,
  Box,
  Cable,
  Check,
  ChevronRight,
  ClipboardCopy,
  Download,
  Edit3,
  Eye,
  FileCode2,
  FileText,
  Folder,
  FolderPlus,
  Globe2,
  HardDrive,
  Home,
  KeyRound,
  Link2,
  Loader2,
  Network,
  Pin,
  Play,
  Power,
  Radio,
  RefreshCw,
  RotateCw,
  Save,
  ScrollText,
  Server,
  SlidersHorizontal,
  Square,
  Terminal,
  Trash2,
  Upload,
  Wrench,
  X,
} from 'lucide-react'
import { api, formatBytes, formatTime } from '../../../api'
import type { ConfirmState } from '../../../components/ConfirmModal'
import { useEscape } from '../../../hooks/useEscape'
import { usePresence } from '../../../shell/motion'
import type {
  ComponentItem,
  Host,
  HostActionsSettings,
  HostComponents,
  HostExtensionKey,
  InitScript,
  OpsSnapshot,
  SFTPEntry,
  SFTPListResult,
  SFTPReadResult,
  SSHKey,
} from '../../../types'
import { Card, EmptyState, Pill, SearchField, Segmented, Tag } from '../../../ui/kit'
import { buildSSHCommand, copyText, HOST_EXTENSION_MAP } from '../hostActions'
import { isDarwin, platformsLabel, scriptMatchesHost } from '../platform'
import { ModalShell, useFocusTrap } from '../../../ui/modal'

export type WorkbenchTab = 'ops' | 'sftp' | 'extensions' | 'shortcuts'

interface Props {
  host: Host | null
  allHosts: Host[]
  initialTab: WorkbenchTab
  focusComponent?: HostExtensionKey | null
  actionsSettings: HostActionsSettings
  scripts: InitScript[]
  managedKeys: SSHKey[]
  onClose: () => void
  onRefreshHosts: () => void
  onScriptsChanged: () => void
  onTasksChange: () => void
  onOpenTerminal: (h: Host, opts?: { cwd?: string; label?: string; command?: string }) => void
  onOpenInit: (h: Host) => void
  onOpenExtension: (h: Host, ext: HostExtensionKey) => void
  onOpenActionsManager: () => void
  onRequestConfirm: (state: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}

const TAB_ITEMS: { id: WorkbenchTab; label: string; icon: any }[] = [
  { id: 'ops', label: '运维速览', icon: Activity },
  { id: 'sftp', label: '文件（SFTP）', icon: Folder },
  { id: 'extensions', label: '工具与扩展', icon: Box },
  { id: 'shortcuts', label: '快捷与维护', icon: Wrench },
]

function extIcon(key: HostExtensionKey) {
  switch (key) {
    case 'tailscale':
    case 'headscale':
      return Network
    case 'frps':
    case 'frpc':
      return Cable
    case 'proxynode':
      return Globe2
  }
}

export function HostWorkbenchDrawer({
  host,
  allHosts,
  initialTab,
  focusComponent,
  actionsSettings,
  scripts,
  managedKeys,
  onClose,
  onRefreshHosts,
  onScriptsChanged,
  onTasksChange,
  onOpenTerminal,
  onOpenInit,
  onOpenExtension,
  onOpenActionsManager,
  onRequestConfirm,
  onNotify,
}: Props) {
  const [tab, setTab] = useState<WorkbenchTab>(initialTab)
  const [probing, setProbing] = useState(false)
  const lastHostRef = useRef<Host | null>(null)
  if (host) lastHostRef.current = host
  const shownHost = host || lastHostRef.current
  const { mounted, state } = usePresence(Boolean(host), 180)

  // Reset active tab when opening or switching host/initialTab
  useEffect(() => {
    if (host) setTab(initialTab)
  }, [host?.id, initialTab])

  // Escape closes drawer (useEscape maintains a LIFO stack so top modals close first)
  useEscape(Boolean(host), onClose)
  const layerRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(layerRef, Boolean(host), 'container')

  const handleProbe = async () => {
    if (!shownHost) return
    setProbing(true)
    try {
      const res = await api<{ ssh_ok: boolean; sudo_ok: boolean; sudo_notice?: string; error?: string }>(
        `/api/hosts/${shownHost.id}/probe`,
        { method: 'POST' },
      )
      if (!res.ssh_ok) onNotify(`${shownHost.name} SSH 连接失败: ${res.error}`, true)
      else if (!res.sudo_ok) onNotify(`${shownHost.name}: ${res.sudo_notice}`, true)
      else onNotify(`${shownHost.name} 状态与组件探测已刷新`)
      onRefreshHosts()
    } catch (e: any) {
      onNotify(e.message || '探测失败', true)
    } finally {
      setProbing(false)
    }
  }

  if (!mounted || !shownHost) return null

  const activeHost = shownHost
  const statusTone = activeHost.status === 'online' ? 'ok' : activeHost.status === 'offline' ? 'error' : 'neutral'
  const statusLabel = activeHost.status === 'online' ? '在线' : activeHost.status === 'offline' ? '离线' : '待检测'

  return createPortal(
    <div
      ref={layerRef}
      data-state={state}
      className="ui-overlay ui-overlay-drawer fixed inset-0 z-40 flex justify-end"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose()
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-label={`机器工作台 · ${activeHost.name}`}
        className="flex h-full w-full max-w-5xl flex-col border-l border-hairline bg-page shadow-2xl"
      >
        {/* Top Header */}
        <div className="shrink-0 border-b border-hairline bg-canvas px-6 pt-5">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2.5">
                <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border border-hairline bg-surface text-ink">
                  <Server className="h-4 w-4" strokeWidth={1.8} />
                </span>
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <h2 className="truncate text-[17px] font-semibold tracking-[-0.01em] text-ink">{activeHost.name}</h2>
                    <Pill tone={statusTone} dot>
                      {statusLabel}
                    </Pill>
                    {activeHost.group_name && <Tag>{activeHost.group_name}</Tag>}
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[12px] text-muted">
                    <span className="font-mono text-body">
                      {activeHost.username}@{activeHost.host}:{activeHost.port}
                    </span>
                    {activeHost.os_info && <span>· {activeHost.os_info}</span>}
                    {activeHost.arch && <span className="font-mono">({activeHost.arch})</span>}
                    {activeHost.uptime_text && <span>· 运行 {activeHost.uptime_text}</span>}
                  </div>
                </div>
              </div>

              {/* Resource chips */}
              {activeHost.status === 'online' && (
                <div className="mt-3 flex flex-wrap items-center gap-2 text-[11.5px]">
                  <Tag>
                    CPU <span className="font-mono font-medium text-ink">{Math.round(activeHost.cpu_usage || 0)}%</span>
                  </Tag>
                  <Tag>
                    内存 <span className="font-mono font-medium text-ink">{Math.round(activeHost.mem_usage || 0)}%</span>
                  </Tag>
                  <Tag>
                    磁盘 <span className="font-mono font-medium text-ink">{Math.round(activeHost.disk_usage || 0)}%</span>
                  </Tag>
                  {activeHost.jump_host_name && <Tag>跳板机：{activeHost.jump_host_name}</Tag>}
                </div>
              )}
            </div>

            <div className="flex shrink-0 items-center gap-1.5">
              <button
                type="button"
                onClick={() => onOpenTerminal(activeHost)}
                className="ui-btn ui-btn-primary h-8"
              >
                <Terminal className="h-3.5 w-3.5" /> 打开终端
              </button>
              <button
                type="button"
                disabled={probing}
                onClick={handleProbe}
                className="ui-btn h-8"
                title="重新探测主机资源与已安装组件状态"
              >
                {probing ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Radio className="h-3.5 w-3.5" />}
                刷新探测
              </button>
              <button
                type="button"
                onClick={onClose}
                aria-label="关闭工作台"
                className="ui-icon-btn h-8 w-8"
              >
                <X className="h-4 w-4" />
              </button>
            </div>
          </div>

          {/* Tab Bar */}
          <div className="mt-4 flex items-center gap-1 overflow-x-auto">
            {TAB_ITEMS.map((t) => {
              const Icon = t.icon
              const active = tab === t.id
              return (
                <button
                  key={t.id}
                  type="button"
                  onClick={() => setTab(t.id)}
                  className={`relative flex shrink-0 items-center gap-1.5 px-3.5 py-2.5 text-[13px] font-medium transition-colors ${
                    active ? 'text-primary' : 'text-muted hover:text-ink'
                  }`}
                >
                  <Icon className="h-3.5 w-3.5" />
                  {t.label}
                  {active && (
                    <span className="absolute inset-x-2 bottom-0 h-[2px] rounded-full bg-primary" />
                  )}
                </button>
              )
            })}
          </div>
        </div>

        {/* Tab Body */}
        <div className="min-h-0 flex-1 overflow-y-auto p-6">
          {tab === 'ops' && (
            <OpsTab
              key={activeHost.id}
              host={activeHost}
              onRequestConfirm={onRequestConfirm}
              onNotify={onNotify}
            />
          )}
          {tab === 'sftp' && (
            <SFTPTab
              key={activeHost.id}
              host={activeHost}
              onRequestConfirm={onRequestConfirm}
              onNotify={onNotify}
            />
          )}
          {tab === 'extensions' && (
            <ExtensionsTab
              key={activeHost.id}
              host={activeHost}
              focusComponent={focusComponent}
              actionsSettings={actionsSettings}
              onRefreshHosts={onRefreshHosts}
              onOpenInit={onOpenInit}
              onOpenExtension={onOpenExtension}
              onOpenActionsManager={onOpenActionsManager}
              onRequestConfirm={onRequestConfirm}
              onNotify={onNotify}
            />
          )}
          {tab === 'shortcuts' && (
            <ShortcutsTab
              key={activeHost.id}
              host={activeHost}
              allHosts={allHosts}
              scripts={scripts}
              managedKeys={managedKeys}
              onScriptsChanged={onScriptsChanged}
              onTasksChange={onTasksChange}
              onOpenTerminal={onOpenTerminal}
              onRequestConfirm={onRequestConfirm}
              onNotify={onNotify}
            />
          )}
        </div>
      </div>
    </div>,
    document.body,
  )
}

/* =========================== Tab 1: Ops Snapshot =========================== */

type OpsSubTab = 'ports' | 'processes' | 'containers' | 'services'

function OpsTab({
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
        <div className="flex items-center gap-2">
          <SearchField value={search} onChange={setSearch} placeholder="搜索端口、进程、容器或服务" className="w-56" />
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

function SFTPTab({
  host,
  onRequestConfirm,
  onNotify,
}: {
  host: Host
  onRequestConfirm: (s: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [curPath, setCurPath] = useState('')
  const [pathInput, setPathInput] = useState('')
  const [homePath, setHomePath] = useState('')
  const [entries, setEntries] = useState<SFTPEntry[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [search, setSearch] = useState('')
  const [dragging, setDragging] = useState(false)
  const dragDepthRef = useRef(0)
  const [uploading, setUploading] = useState(false)
  const fileInputRef = useRef<HTMLInputElement | null>(null)

  // Mkdir / Rename inline prompts
  const [mkdirOpen, setMkdirOpen] = useState(false)
  const [mkdirName, setMkdirName] = useState('')
  const [renaming, setRenaming] = useState<SFTPEntry | null>(null)
  const [renameVal, setRenameVal] = useState('')

  // Text editor state
  const [editor, setEditor] = useState<(SFTPReadResult & { draft: string; backup: boolean }) | null>(null)
  const [editorLoading, setEditorLoading] = useState(false)
  const [editorSaving, setEditorSaving] = useState(false)

  const requestCloseEditor = useCallback(() => {
    if (!editor) return
    if (editor.draft !== editor.content) {
      onRequestConfirm({
        title: `放弃未保存的修改 · ${editor.name}`,
        description: '当前文件内容尚未保存，关闭后修改将丢失。确定放弃并关闭吗？',
        confirmLabel: '放弃修改',
        danger: true,
        onConfirm: () => setEditor(null),
      })
      return
    }
    setEditor(null)
  }, [editor, onRequestConfirm])

  useEscape(Boolean(editor), requestCloseEditor)

  const loadDir = useCallback(
    async (targetPath = '') => {
      setLoading(true)
      setError('')
      try {
        const q = targetPath ? `?path=${encodeURIComponent(targetPath)}` : ''
        const res = await api<SFTPListResult>(`/api/hosts/${host.id}/sftp/list${q}`)
        setCurPath(res.path)
        setPathInput(res.path)
        setHomePath(res.home)
        setEntries(res.entries || [])
      } catch (e: any) {
        setError(e.message || '读取远端目录失败')
      } finally {
        setLoading(false)
      }
    },
    [host.id],
  )

  useEffect(() => {
    loadDir('')
  }, [loadDir])

  const openEditor = async (entry: SFTPEntry) => {
    setEditorLoading(true)
    try {
      const res = await api<SFTPReadResult>(
        `/api/hosts/${host.id}/sftp/read?path=${encodeURIComponent(entry.path)}`,
      )
      setEditor({ ...res, draft: res.content, backup: true })
    } catch (e: any) {
      onNotify(e.message || '无法在线打开该文件', true)
    } finally {
      setEditorLoading(false)
    }
  }

  const saveEditor = useCallback(async () => {
    if (!editor) return
    setEditorSaving(true)
    try {
      const res = await api<{ ok: boolean; backed_up: boolean }>(`/api/hosts/${host.id}/sftp/write`, {
        method: 'PUT',
        body: JSON.stringify({
          path: editor.path,
          content: editor.draft,
          backup: editor.backup,
        }),
      })
      setEditor((prev) => (prev ? { ...prev, content: prev.draft } : null))
      onNotify(res.backed_up ? `已保存 ${editor.name}（原文件已备份为 .bak）` : `已保存 ${editor.name}`)
      loadDir(curPath)
    } catch (e: any) {
      onNotify(e.message || '保存失败', true)
    } finally {
      setEditorSaving(false)
    }
  }, [editor, host.id, curPath, loadDir, onNotify])

  // Cmd/Ctrl+S inside editor
  useEffect(() => {
    if (!editor) return
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 's') {
        e.preventDefault()
        saveEditor()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [editor, saveEditor])

  const uploadFiles = async (files: FileList | File[]) => {
    const arr = Array.from(files)
    if (arr.length === 0) return
    setUploading(true)
    try {
      const fd = new FormData()
      fd.append('path', curPath || homePath)
      for (const f of arr) fd.append('file', f)
      const res = await api<{ uploaded: { name: string }[] }>(`/api/hosts/${host.id}/sftp/upload`, {
        method: 'POST',
        body: fd,
      })
      onNotify(`已上传 ${res.uploaded.length} 个文件至 ${curPath}`)
      loadDir(curPath)
    } catch (e: any) {
      onNotify(e.message || '上传失败', true)
    } finally {
      setUploading(false)
    }
  }

  const submitMkdir = async (e: React.FormEvent) => {
    e.preventDefault()
    const name = mkdirName.trim()
    if (!name) return
    try {
      await api(`/api/hosts/${host.id}/sftp/mkdir`, {
        method: 'POST',
        body: JSON.stringify({ dir: curPath, name }),
      })
      setMkdirName('')
      setMkdirOpen(false)
      onNotify(`已创建目录 ${name}`)
      loadDir(curPath)
    } catch (err: any) {
      onNotify(err.message || '创建目录失败', true)
    }
  }

  const submitRename = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!renaming) return
    const nextName = renameVal.trim()
    if (!nextName || nextName === renaming.name) {
      setRenaming(null)
      return
    }
    const parentDir = curPath === '/' ? '' : curPath
    const to = `${parentDir}/${nextName}`
    try {
      await api(`/api/hosts/${host.id}/sftp/rename`, {
        method: 'POST',
        body: JSON.stringify({ from: renaming.path, to }),
      })
      setRenaming(null)
      onNotify(`已重命名为 ${nextName}`)
      loadDir(curPath)
    } catch (err: any) {
      onNotify(err.message || '重命名失败', true)
    }
  }

  const deleteEntry = (entry: SFTPEntry) => {
    onRequestConfirm({
      title: `删除${entry.is_dir && !entry.is_symlink ? '目录' : '文件'} · ${entry.name}`,
      description:
        entry.is_dir && !entry.is_symlink
          ? `确定递归删除远端目录「${entry.path}」及其全部子内容吗？此操作不可恢复。`
          : `确定删除远端文件「${entry.path}」吗？此操作不可恢复。`,
      confirmLabel: '确认删除',
      danger: true,
      onConfirm: async () => {
        try {
          await api(`/api/hosts/${host.id}/sftp/delete`, {
            method: 'POST',
            body: JSON.stringify({ path: entry.path, recursive: entry.is_dir && !entry.is_symlink }),
          })
          onNotify(`已删除 ${entry.name}`)
          loadDir(curPath)
        } catch (err: any) {
          onNotify(err.message || '删除失败', true)
        }
      },
    })
  }

  const segments = useMemo(() => {
    if (!curPath || curPath === '/') return []
    const parts = curPath.split('/').filter(Boolean)
    return parts.map((name, idx) => ({
      name,
      path: '/' + parts.slice(0, idx + 1).join('/'),
    }))
  }, [curPath])

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase()
    return entries.filter((e) => !q || e.name.toLowerCase().includes(q))
  }, [entries, search])

  return (
    <div className="space-y-4">
      {/* Toolbar */}
      <div className="flex flex-wrap items-center gap-2">
        <button type="button" onClick={() => loadDir(homePath || '')} className="ui-btn h-8 px-2.5" title="回到家目录">
          <Home className="h-3.5 w-3.5" />
        </button>
        <button type="button" onClick={() => loadDir('/')} className="ui-btn h-8 px-2.5 font-mono" title="根目录 /">
          /
        </button>
        <form
          onSubmit={(e) => {
            e.preventDefault()
            loadDir(pathInput)
          }}
          className="min-w-[200px] flex-1"
        >
          <input
            value={pathInput}
            onChange={(e) => setPathInput(e.target.value)}
            placeholder="/etc/caddy"
            className="ui-input h-8 font-mono text-[12.5px]"
          />
        </form>
        <button type="button" onClick={() => setMkdirOpen((v) => !v)} className="ui-btn h-8">
          <FolderPlus className="h-3.5 w-3.5" /> 新建文件夹
        </button>
        <button
          type="button"
          disabled={uploading}
          onClick={() => fileInputRef.current?.click()}
          className="ui-btn ui-btn-primary h-8"
        >
          {uploading ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Upload className="h-3.5 w-3.5" />}
          上传文件
        </button>
        <input
          ref={fileInputRef}
          type="file"
          multiple
          className="hidden"
          onChange={(e) => {
            if (e.target.files) uploadFiles(e.target.files)
            e.target.value = ''
          }}
        />
        <button type="button" disabled={loading} onClick={() => loadDir(curPath)} className="ui-icon-btn h-8 w-8" title="刷新目录">
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
        </button>
      </div>

      {/* Breadcrumbs + filter */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <nav className="flex flex-wrap items-center gap-1 text-[12px] text-muted" aria-label="路径导航">
          <button type="button" onClick={() => loadDir('/')} className="rounded px-1.5 py-0.5 font-mono hover:bg-surface-strong hover:text-ink">
            /
          </button>
          {segments.map((seg) => (
            <span key={seg.path} className="flex items-center gap-1">
              <ChevronRight className="h-3 w-3 text-muted-soft" />
              <button
                type="button"
                onClick={() => loadDir(seg.path)}
                className="rounded px-1.5 py-0.5 font-mono hover:bg-surface-strong hover:text-ink"
              >
                {seg.name}
              </button>
            </span>
          ))}
        </nav>
        <SearchField value={search} onChange={setSearch} placeholder="过滤当前目录" className="w-48" />
      </div>

      {/* Inline mkdir bar */}
      {mkdirOpen && (
        <form onSubmit={submitMkdir} className="flex items-center gap-2 rounded-xl border border-hairline bg-canvas p-3">
          <FolderPlus className="h-4 w-4 text-muted" />
          <input
            autoFocus
            value={mkdirName}
            onChange={(e) => setMkdirName(e.target.value)}
            placeholder="输入新文件夹名称…"
            className="ui-input h-8 flex-1 text-[13px]"
          />
          <button type="submit" className="ui-btn ui-btn-primary h-8">
            创建
          </button>
          <button type="button" onClick={() => setMkdirOpen(false)} className="ui-btn h-8">
            取消
          </button>
        </form>
      )}

      {error && (
        <div className="rounded-xl border border-hairline border-l-[3px] border-l-tone-error bg-canvas px-4 py-3 text-[13px] text-tone-error">
          {error}
        </div>
      )}

      {/* File list with Drag & Drop Upload */}
      <div
        onDragEnter={(e) => {
          e.preventDefault()
          dragDepthRef.current += 1
          setDragging(true)
        }}
        onDragOver={(e) => {
          e.preventDefault()
        }}
        onDragLeave={() => {
          dragDepthRef.current = Math.max(0, dragDepthRef.current - 1)
          if (dragDepthRef.current === 0) setDragging(false)
        }}
        onDrop={(e) => {
          e.preventDefault()
          dragDepthRef.current = 0
          setDragging(false)
          if (e.dataTransfer.files?.length) uploadFiles(e.dataTransfer.files)
        }}
        className={`ui-card relative overflow-hidden transition-colors ${dragging ? 'ring-2 ring-primary' : ''}`}
      >
        {dragging && (
          <div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center bg-primary-soft/80 backdrop-blur-xs">
            <div className="flex items-center gap-2 rounded-xl border border-primary/40 bg-canvas px-5 py-3 text-[13px] font-medium text-primary shadow-lg">
              <Upload className="h-4 w-4" /> 松开即可上传至 {curPath}
            </div>
          </div>
        )}

        <div className="overflow-x-auto">
          <table className="ui-table">
            <thead>
              <tr>
                <th>名称</th>
                <th className="w-24">大小</th>
                <th className="w-20">权限</th>
                <th className="w-40">修改时间</th>
                <th className="w-px text-right">操作</th>
              </tr>
            </thead>
            <tbody>
              {curPath && curPath !== '/' && (
                <tr
                  onClick={() => loadDir(curPath.slice(0, curPath.lastIndexOf('/')) || '/')}
                  className="cursor-pointer"
                >
                  <td colSpan={5} className="font-mono text-[12.5px] text-muted">
                    ..（返回上级目录）
                  </td>
                </tr>
              )}
              {loading && entries.length === 0 ? (
                <tr>
                  <td colSpan={5} className="py-12 text-center text-[13px] text-muted">
                    <Loader2 className="mr-1.5 inline h-4 w-4 animate-spin" /> 正在列出目录…
                  </td>
                </tr>
              ) : filtered.length === 0 ? (
                <tr>
                  <td colSpan={5} className="py-12 text-center text-[13px] text-muted">
                    {search ? '没有匹配的文件' : '当前目录为空（可将文件拖拽到此处上传）'}
                  </td>
                </tr>
              ) : (
                filtered.map((entry) => (
                  <tr key={entry.path}>
                    <td>
                      {renaming?.path === entry.path ? (
                        <form onSubmit={submitRename} className="flex items-center gap-1.5">
                          <input
                            autoFocus
                            value={renameVal}
                            onChange={(e) => setRenameVal(e.target.value)}
                            className="ui-input h-7 w-56 font-mono text-[12.5px]"
                          />
                          <button type="submit" className="ui-btn ui-btn-primary h-7 px-2 text-[12px]">
                            确定
                          </button>
                          <button type="button" onClick={() => setRenaming(null)} className="ui-btn h-7 px-2 text-[12px]">
                            取消
                          </button>
                        </form>
                      ) : (
                        <button
                          type="button"
                          onClick={() => (entry.is_dir ? loadDir(entry.path) : openEditor(entry))}
                          className="flex max-w-md items-center gap-2 text-left hover:text-primary"
                        >
                          {entry.is_dir ? (
                            <Folder className="h-4 w-4 shrink-0 text-primary" />
                          ) : entry.is_symlink ? (
                            <Link2 className="h-4 w-4 shrink-0 text-muted" />
                          ) : (
                            <FileText className="h-4 w-4 shrink-0 text-muted" />
                          )}
                          <span className="truncate font-mono text-[12.5px] font-medium text-ink">
                            {entry.name}
                          </span>
                          {entry.is_symlink && <Tag>链接</Tag>}
                        </button>
                      )}
                    </td>
                    <td className="font-mono text-[12px] tabular-nums text-muted">
                      {entry.is_dir ? '—' : formatBytes(entry.size)}
                    </td>
                    <td className="font-mono text-[12px] text-muted">{entry.perm}</td>
                    <td className="whitespace-nowrap text-[12px] text-muted">{formatTime(entry.mod_time)}</td>
                    <td>
                      <div className="flex items-center justify-end gap-1">
                        {!entry.is_dir && (
                          <>
                            <button
                              type="button"
                              disabled={editorLoading}
                              onClick={() => openEditor(entry)}
                              className="ui-icon-btn h-7 w-7"
                              title="在线查看 / 编辑（≤ 2 MB 文本）"
                            >
                              <FileCode2 className="h-3.5 w-3.5" />
                            </button>
                            <a
                              href={`/api/hosts/${host.id}/sftp/download?path=${encodeURIComponent(entry.path)}`}
                              download={entry.name}
                              className="ui-icon-btn h-7 w-7"
                              title="下载文件"
                            >
                              <Download className="h-3.5 w-3.5" />
                            </a>
                          </>
                        )}
                        <button
                          type="button"
                          onClick={() => {
                            setRenaming(entry)
                            setRenameVal(entry.name)
                          }}
                          className="ui-icon-btn h-7 w-7"
                          title="重命名"
                        >
                          <Edit3 className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={() => deleteEntry(entry)}
                          className="ui-icon-btn h-7 w-7 hover:!text-tone-error"
                          title="删除"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Text File Editor Modal */}
      {editor && (
        <ModalShell
          overlayProps={{
            onMouseDown: (e) => {
              if (e.target === e.currentTarget) requestCloseEditor()
            },
          }}
        >
          <div className="flex h-[82vh] w-full max-w-4xl flex-col overflow-hidden rounded-2xl border border-hairline bg-canvas shadow-2xl">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline-soft bg-surface px-5 py-3">
              <div className="min-w-0">
                <div className="flex items-center gap-2">
                  <FileCode2 className="h-4 w-4 shrink-0 text-primary" />
                  <span className="truncate font-mono text-[13.5px] font-semibold text-ink">{editor.path}</span>
                  {editor.draft !== editor.content && <Pill tone="warn">未保存</Pill>}
                </div>
                <div className="mt-0.5 font-mono text-[11.5px] text-muted">
                  权限 {editor.perm} · {formatBytes(new TextEncoder().encode(editor.draft).length)}
                </div>
              </div>
              <div className="flex items-center gap-2">
                <label className="flex cursor-pointer items-center gap-1.5 text-[12px] text-body">
                  <input
                    type="checkbox"
                    checked={editor.backup}
                    onChange={(e) => setEditor((p) => (p ? { ...p, backup: e.target.checked } : null))}
                  />
                  保存前备份 .bak
                </label>
                <button
                  type="button"
                  disabled={editorSaving || editor.draft === editor.content}
                  onClick={saveEditor}
                  className="ui-btn ui-btn-primary h-8"
                >
                  {editorSaving ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Save className="h-3.5 w-3.5" />}
                  保存
                </button>
                <button
                  type="button"
                  onClick={requestCloseEditor}
                  className="ui-icon-btn h-8 w-8"
                  aria-label="关闭编辑器"
                >
                  <X className="h-4 w-4" />
                </button>
              </div>
            </div>
            <textarea
              spellCheck={false}
              value={editor.draft}
              onChange={(e) => setEditor((p) => (p ? { ...p, draft: e.target.value } : null))}
              className="min-h-0 flex-1 resize-none bg-canvas p-4 font-mono text-[12.5px] leading-relaxed text-ink outline-none"
            />
          </div>
        </ModalShell>
      )}
    </div>
  )
}

/* =========================== Tab 3: Tools & Extensions =========================== */

function ExtensionsTab({
  host,
  focusComponent,
  actionsSettings,
  onRefreshHosts,
  onOpenInit,
  onOpenExtension,
  onOpenActionsManager,
  onRequestConfirm,
  onNotify,
}: {
  host: Host
  focusComponent?: HostExtensionKey | null
  actionsSettings: HostActionsSettings
  onRefreshHosts: () => void
  onOpenInit: (h: Host) => void
  onOpenExtension: (h: Host, ext: HostExtensionKey) => void
  onOpenActionsManager: () => void
  onRequestConfirm: (s: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [items, setItems] = useState<ComponentItem[]>([])
  const [loading, setLoading] = useState(false)
  const [live, setLive] = useState(false)
  const [probeErr, setProbeErr] = useState('')
  const [showHidden, setShowHidden] = useState(false)
  const [busyKey, setBusyKey] = useState<string | null>(null)

  const loadComponents = useCallback(
    async (cachedOnly = false) => {
      setLoading(true)
      try {
        const res = await api<{
          live: boolean
          error?: string
          components: HostComponents
          items: ComponentItem[]
        }>(`/api/hosts/${host.id}/components${cachedOnly ? '?cached=1' : ''}`)
        setItems(res.items || [])
        setLive(Boolean(res.live))
        setProbeErr(res.error || '')
      } catch (e: any) {
        setProbeErr(e.message || '加载组件状态失败')
      } finally {
        setLoading(false)
      }
    },
    [host.id],
  )

  const didInitialLiveRef = useRef(false)
  useEffect(() => {
    didInitialLiveRef.current = true
    // Load cached first for instant render, then live probe once on open/host switch
    loadComponents(true).then(() => loadComponents(false))
  }, [loadComponents])

  useEffect(() => {
    // When host refreshes (e.g. header probe or install finished), pull fresh cached components without extra SSH dial
    if (!didInitialLiveRef.current) return
    loadComponents(true)
  }, [host.updated_at, loadComponents])

  useEffect(() => {
    if (!focusComponent) return
    const raf = requestAnimationFrame(() => {
      document.getElementById(`wb-comp-${focusComponent}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
    })
    return () => cancelAnimationFrame(raf)
  }, [focusComponent, items.length])

  const controlComponent = (item: ComponentItem, action: 'start' | 'stop' | 'restart' | 'uninstall') => {
    const run = async () => {
      setBusyKey(`${item.name}:${action}`)
      try {
        const res = await api<{ output?: string; items?: ComponentItem[] }>(
          `/api/hosts/${host.id}/components/${item.name}/control`,
          {
            method: 'POST',
            body: JSON.stringify({ action, confirm: action === 'uninstall' }),
          },
        )
        if (res.items) setItems(res.items)
        onNotify(res.output || `${item.label} 已执行 ${action}`)
        onRefreshHosts()
      } catch (e: any) {
        onNotify(e.message || '执行组件操作失败', true)
      } finally {
        setBusyKey(null)
      }
    }

    if (action === 'uninstall') {
      onRequestConfirm({
        title: `卸载组件 · ${item.label}`,
        description: `确定卸载 ${host.name} 上的 ${item.label} 吗？将停止并移除对应托管服务与二进制文件（原配置会保留为 .removed 备份）。`,
        confirmLabel: '确认卸载',
        danger: true,
        onConfirm: run,
      })
    } else if (action === 'stop') {
      onRequestConfirm({
        title: `停止组件 · ${item.label}`,
        description: `确定停止 ${host.name} 上的 ${item.label} 服务吗？`,
        confirmLabel: '确认停止',
        danger: true,
        onConfirm: run,
      })
    } else {
      run()
    }
  }

  const order = actionsSettings.prefs?.extension_order || ['tailscale', 'headscale', 'frps', 'frpc', 'proxynode']
  const orderedItems = useMemo(() => {
    const map = new Map(items.map((it) => [it.name, it]))
    const out: ComponentItem[] = []
    for (const key of order) {
      const it = map.get(key)
      if (it) out.push(it)
    }
    for (const it of items) {
      if (!out.some((x) => x.name === it.name)) out.push(it)
    }
    return out
  }, [items, order])

  const installedItems = orderedItems.filter((it) => it.installed)
  const uninstalledAll = orderedItems.filter((it) => !it.installed)
  const visibleInstallable = uninstalledAll.filter(
    (it) => showHidden || Boolean(actionsSettings.effective_extensions?.[it.name]),
  )
  const hiddenCount = uninstalledAll.length - visibleInstallable.length

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-[12.5px] text-muted">
          <Pill tone={live ? 'ok' : 'neutral'} dot>
            {live ? '实时探测' : '缓存状态'}
          </Pill>
          {probeErr && <span className="text-tone-warn">{probeErr}</span>}
        </div>
        <div className="flex items-center gap-2">
          <button type="button" onClick={onOpenActionsManager} className="ui-btn h-8">
            <SlidersHorizontal className="h-3.5 w-3.5" /> 快捷操作管理
          </button>
          <button type="button" disabled={loading} onClick={() => loadComponents(false)} className="ui-btn h-8">
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} /> 刷新状态
          </button>
        </div>
      </div>

      {/* Section A: Installed Components */}
      <section className="space-y-3">
        <div className="flex items-baseline justify-between">
          <h3 className="text-[13.5px] font-semibold text-ink">
            已安装组件 <span className="ml-1 font-mono text-[12px] font-normal text-muted">{installedItems.length}</span>
          </h3>
          <span className="text-[12px] text-muted">已探测到的组件直接管理启停、重配与卸载，不再重复提示安装</span>
        </div>

        {installedItems.length === 0 ? (
          <div className="ui-card px-5 py-6 text-center text-[13px] text-muted">
            暂未探测到已安装的扩展组件（可在下方按需一键安装）
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
            {installedItems.map((it) => {
              const Icon = extIcon(it.name)
              const focused = focusComponent === it.name
              const busy = busyKey?.startsWith(`${it.name}:`)
              return (
                <div
                  key={it.name}
                  id={`wb-comp-${it.name}`}
                  className={`ui-card flex flex-col justify-between gap-3 p-4 transition-all ${
                    focused ? 'ring-2 ring-primary' : ''
                  }`}
                >
                  <div>
                    <div className="flex items-start justify-between gap-2">
                      <div className="flex items-center gap-2.5">
                        <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-hairline bg-surface text-ink">
                          <Icon className="h-4 w-4" />
                        </span>
                        <div>
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="font-semibold text-ink">{it.label}</span>
                            <Pill tone={it.running ? 'ok' : 'neutral'} dot>
                              {it.running ? '运行中' : '已停止'}
                            </Pill>
                            {it.managed && <Tag>Dashbord 托管</Tag>}
                          </div>
                          <div className="mt-0.5 font-mono text-[11.5px] text-muted">
                            {it.version ? `v${it.version.replace(/^v/i, '')}` : it.service_name}
                            {it.summary ? ` · ${it.summary}` : ''}
                          </div>
                        </div>
                      </div>
                    </div>
                    <p className="mt-2 text-[12px] leading-relaxed text-muted">{it.description}</p>
                  </div>

                  <div className="flex flex-wrap items-center gap-1.5 border-t border-hairline-soft pt-3">
                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => onOpenExtension(host, it.name)}
                      className="ui-btn h-7 px-2.5 text-[12px]"
                    >
                      <Wrench className="h-3 w-3" /> 重新配置
                    </button>
                    {it.running ? (
                      <>
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => controlComponent(it, 'restart')}
                          className="ui-btn h-7 px-2.5 text-[12px]"
                        >
                          <RotateCw className={`h-3 w-3 ${busyKey === `${it.name}:restart` ? 'animate-spin' : ''}`} /> 重启
                        </button>
                        <button
                          type="button"
                          disabled={Boolean(busy)}
                          onClick={() => controlComponent(it, 'stop')}
                          className="ui-btn h-7 px-2.5 text-[12px]"
                        >
                          <Square className="h-3 w-3" /> 停止
                        </button>
                      </>
                    ) : (
                      <button
                        type="button"
                        disabled={Boolean(busy)}
                        onClick={() => controlComponent(it, 'start')}
                        className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]"
                      >
                        <Play className="h-3 w-3" /> 启动
                      </button>
                    )}
                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => controlComponent(it, 'uninstall')}
                      className="ui-btn ml-auto h-7 px-2.5 text-[12px] hover:!text-tone-error"
                    >
                      <Trash2 className="h-3 w-3" /> 卸载
                    </button>
                  </div>
                </div>
              )
            })}
          </div>
        )}
      </section>

      {/* Section B: Installable Extensions & Host Init */}
      <section className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-[13.5px] font-semibold text-ink">
            可安装扩展与初始化
          </h3>
          {hiddenCount > 0 && (
            <button
              type="button"
              onClick={() => setShowHidden((v) => !v)}
              className="inline-flex items-center gap-1 text-[12px] font-medium text-primary hover:underline"
            >
              <Eye className="h-3.5 w-3.5" />
              {showHidden ? '收起未启用扩展' : `展开全部隐藏扩展（+${hiddenCount}）`}
            </button>
          )}
        </div>

        <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
          {/* Always offer Host Init playbook */}
          <div className="ui-card flex flex-col justify-between gap-3 p-4">
            <div>
              <div className="flex items-center gap-2.5">
                <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-hairline bg-surface text-ink">
                  <Wrench className="h-4 w-4" />
                </span>
                <div>
                  <div className="font-semibold text-ink">新机初始化</div>
                  <div className="text-[11.5px] text-muted">一键安装 Docker / Caddy / Node / uv 等基础环境</div>
                </div>
              </div>
            </div>
            <div className="flex items-center justify-end border-t border-hairline-soft pt-3">
              <button type="button" onClick={() => onOpenInit(host)} className="ui-btn ui-btn-primary h-7 px-3 text-[12px]">
                选择脚本执行
              </button>
            </div>
          </div>

          {visibleInstallable.map((it) => {
            const Icon = extIcon(it.name)
            const meta = HOST_EXTENSION_MAP[it.name]
            const unsupported = !it.supported || (meta?.linuxOnly && isDarwin(host))
            return (
              <div key={it.name} className={`ui-card flex flex-col justify-between gap-3 p-4 ${unsupported ? 'opacity-60' : ''}`}>
                <div>
                  <div className="flex items-center gap-2.5">
                    <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-hairline bg-surface text-muted">
                      <Icon className="h-4 w-4" />
                    </span>
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="font-semibold text-ink">{it.label}</span>
                        <Tag>未安装</Tag>
                        {unsupported && <Tag>仅 Linux 支持</Tag>}
                      </div>
                      <div className="mt-0.5 text-[11.5px] text-muted">{it.description}</div>
                    </div>
                  </div>
                </div>
                <div className="flex items-center justify-between border-t border-hairline-soft pt-3">
                  <span className="text-[11.5px] text-muted-soft">关联：{meta?.connectorLabel}</span>
                  <button
                    type="button"
                    disabled={unsupported}
                    onClick={() => onOpenExtension(host, it.name)}
                    className="ui-btn ui-btn-primary h-7 px-3 text-[12px] disabled:opacity-40"
                  >
                    {it.name === 'tailscale' ? '加入网络' : '一键安装'}
                  </button>
                </div>
              </div>
            )
          })}
        </div>
      </section>
    </div>
  )
}

/* =========================== Tab 4: Shortcuts & Maintenance =========================== */

function ShortcutsTab({
  host,
  allHosts,
  scripts,
  managedKeys,
  onScriptsChanged,
  onTasksChange,
  onOpenTerminal,
  onRequestConfirm,
  onNotify,
}: {
  host: Host
  allHosts: Host[]
  scripts: InitScript[]
  managedKeys: SSHKey[]
  onScriptsChanged: () => void
  onTasksChange: () => void
  onOpenTerminal: (h: Host, opts?: { cwd?: string; label?: string; command?: string }) => void
  onRequestConfirm: (s: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [copiedSSH, setCopiedSSH] = useState(false)
  const [keySource, setKeySource] = useState<'managed' | 'custom'>(managedKeys.length > 0 ? 'managed' : 'custom')
  const [selectedKeyId, setSelectedKeyId] = useState(managedKeys[0]?.id || '')
  const [customPubKey, setCustomPubKey] = useState('')
  const [pushingKey, setPushingKey] = useState(false)

  const [runningScriptId, setRunningScriptId] = useState<string | null>(null)
  const [pinningId, setPinningId] = useState<string | null>(null)

  const [maintBusy, setMaintBusy] = useState<string | null>(null)
  const [maintOutput, setMaintOutput] = useState<{ title: string; content: string } | null>(null)

  useEffect(() => {
    if (!selectedKeyId && managedKeys.length > 0) {
      setSelectedKeyId(managedKeys[0].id)
      if (!customPubKey) setKeySource('managed')
    }
  }, [managedKeys, selectedKeyId, customPubKey])

  const sshCmd = useMemo(() => buildSSHCommand(host, allHosts), [host, allHosts])

  const copySSHCmd = async () => {
    const ok = await copyText(sshCmd)
    if (ok) {
      setCopiedSSH(true)
      onNotify('已复制 SSH 连接命令')
      setTimeout(() => setCopiedSSH(false), 1800)
    } else {
      onNotify('复制失败，请手动选中复制', true)
    }
  }

  const pushKey = async () => {
    if (keySource === 'managed' && !selectedKeyId) {
      onNotify('请先选择一个托管 SSH 密钥', true)
      return
    }
    if (keySource === 'custom' && !customPubKey.trim()) {
      onNotify('请粘贴 OpenSSH 公钥内容（ssh-ed25519 / ssh-rsa ...）', true)
      return
    }
    setPushingKey(true)
    try {
      const res = await api<{ message: string; fingerprint: string }>(`/api/hosts/${host.id}/ssh/push-key`, {
        method: 'POST',
        body: JSON.stringify(
          keySource === 'managed' ? { ssh_key_id: selectedKeyId } : { public_key: customPubKey.trim() },
        ),
      })
      onNotify(res.message || '公钥已推送')
      if (keySource === 'custom') setCustomPubKey('')
    } catch (e: any) {
      onNotify(e.message || '分发公钥失败', true)
    } finally {
      setPushingKey(false)
    }
  }

  const compatibleScripts = useMemo(() => {
    const list = scripts.filter((sc) => scriptMatchesHost(sc.platforms || '', host.os_family))
    return [...list].sort((a, b) => Number(Boolean(b.pinned_to_host_menu)) - Number(Boolean(a.pinned_to_host_menu)))
  }, [scripts, host.os_family])

  const runScriptBackground = async (sc: InitScript) => {
    setRunningScriptId(sc.id)
    try {
      await api('/api/init-tasks', {
        method: 'POST',
        body: JSON.stringify({ host_ids: [host.id], script_ids: [sc.id], custom_script: '' }),
      })
      onNotify(`已在后台启动「${sc.name}」(${host.name})，可在任务托盘或初始化页查看实时日志`)
      onTasksChange()
    } catch (e: any) {
      onNotify(e.message || '启动任务失败', true)
    } finally {
      setRunningScriptId(null)
    }
  }

  const sendScriptToTerminal = (sc: InitScript) => {
    onOpenTerminal(host, { label: sc.name, command: sc.script })
  }

  const togglePin = async (sc: InitScript) => {
    setPinningId(sc.id)
    try {
      await api(`/api/init-scripts/${sc.id}/quick`, {
        method: 'PATCH',
        body: JSON.stringify({
          pinned_to_host_menu: !sc.pinned_to_host_menu,
          exec_mode: sc.exec_mode || 'task',
        }),
      })
      onScriptsChanged()
    } catch (e: any) {
      onNotify(e.message || '更新钉选失败', true)
    } finally {
      setPinningId(null)
    }
  }

  const runSystemAction = (action: 'docker_prune' | 'journal_vacuum' | 'reboot', label: string, desc: string, danger = false) => {
    onRequestConfirm({
      title: `${label} · ${host.name}`,
      description: desc,
      confirmLabel: `确认${label}`,
      danger,
      scene: 'host_danger',
      onConfirm: async () => {
        setMaintBusy(action)
        try {
          const res = await api<{ output: string }>(`/api/hosts/${host.id}/ops/action`, {
            method: 'POST',
            body: JSON.stringify({ action, confirm: true }),
          })
          onNotify(`${label}已执行`)
          setMaintOutput({ title: label, content: res.output || '执行完成（无额外输出）' })
        } catch (e: any) {
          onNotify(e.message || `${label}失败`, true)
        } finally {
          setMaintBusy(null)
        }
      },
    })
  }

  const viewSystemLogs = async () => {
    setMaintBusy('logs')
    try {
      const res = await api<{ content: string }>(`/api/hosts/${host.id}/ops/logs?kind=system&lines=200`)
      setMaintOutput({ title: '系统日志 (journalctl)', content: res.content || '（暂无系统日志）' })
    } catch (e: any) {
      onNotify(e.message || '读取系统日志失败', true)
    } finally {
      setMaintBusy(null)
    }
  }

  return (
    <div className="space-y-6">
      {/* 1. Quick Commands & Pinned Init Scripts */}
      <Card
        title="快捷命令与初始化脚本"
        description="支持一键在后台流式执行，或直接发往交互式 Web 终端；点图钉可钉选到机器页行菜单。"
      >
        {compatibleScripts.length === 0 ? (
          <EmptyState icon={Terminal} title="暂无适用脚本" description="可在「初始化脚本」页新增常用运维命令或脚本。" />
        ) : (
          <div className="divide-y divide-hairline-soft">
            {compatibleScripts.map((sc) => (
              <div key={sc.id} className="flex flex-wrap items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="truncate text-[13px] font-medium text-ink">{sc.name}</span>
                    {sc.pinned_to_host_menu && (
                      <Pill tone="info">
                        <Pin className="h-3 w-3" /> 已钉选
                      </Pill>
                    )}
                    <Tag>{platformsLabel(sc.platforms || '')}</Tag>
                    <Tag>{sc.exec_mode === 'terminal' ? '默认发终端' : '默认后台'}</Tag>
                  </div>
                  {sc.description && <div className="mt-0.5 truncate text-[12px] text-muted">{sc.description}</div>}
                </div>
                <div className="flex shrink-0 items-center gap-1.5">
                  <button
                    type="button"
                    disabled={pinningId === sc.id}
                    onClick={() => togglePin(sc)}
                    title={sc.pinned_to_host_menu ? '取消钉选到机器行菜单' : '钉选到机器行菜单'}
                    className={`ui-icon-btn h-7 w-7 ${sc.pinned_to_host_menu ? '!text-primary' : ''}`}
                  >
                    <Pin className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    disabled={runningScriptId === sc.id}
                    onClick={() => runScriptBackground(sc)}
                    className="ui-btn h-7 px-2.5 text-[12px]"
                  >
                    {runningScriptId === sc.id ? <Loader2 className="h-3 w-3 animate-spin" /> : <Play className="h-3 w-3" />}
                    后台执行
                  </button>
                  <button
                    type="button"
                    onClick={() => sendScriptToTerminal(sc)}
                    className="ui-btn h-7 px-2.5 text-[12px]"
                  >
                    <Terminal className="h-3 w-3" /> 发往终端
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}
      </Card>

      {/* 2. SSH Connection Helper & Push Public Key */}
      <Card
        title="SSH 连接助手与免密分发"
        description="快速复制本机终端直连命令（自动包含 -J 跳板机链与端口），或将托管 SSH 公钥安全写入目标机 authorized_keys。"
      >
        <div className="space-y-4">
          <div>
            <div className="ui-label">完整 SSH 命令</div>
            <div className="flex items-center gap-2">
              <code className="flex-1 overflow-x-auto rounded-lg border border-hairline bg-surface px-3 py-2 font-mono text-[12.5px] text-ink">
                {sshCmd}
              </code>
              <button type="button" onClick={copySSHCmd} className="ui-btn shrink-0">
                {copiedSSH ? <Check className="h-3.5 w-3.5 text-tone-ok" /> : <ClipboardCopy className="h-3.5 w-3.5" />}
                {copiedSSH ? '已复制' : '复制命令'}
              </button>
            </div>
          </div>

          <div className="border-t border-hairline-soft pt-4">
            <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
              <span className="text-[12.5px] font-medium text-ink">一键分发公钥至 ~/.ssh/authorized_keys</span>
              <Segmented<'managed' | 'custom'>
                value={keySource}
                onChange={setKeySource}
                options={[
                  { value: 'managed', label: '托管 SSH 密钥', count: managedKeys.length },
                  { value: 'custom', label: '手动粘贴公钥' },
                ]}
              />
            </div>

            {keySource === 'managed' ? (
              managedKeys.length === 0 ? (
                <div className="rounded-lg border border-hairline-soft bg-surface px-3.5 py-3 text-[12px] text-muted">
                  密钥库中暂无托管密钥，请先在机器页右上角「SSH 密钥库」添加，或切换到「手动粘贴公钥」。
                </div>
              ) : (
                <div className="flex flex-wrap items-center gap-2">
                  <select
                    value={selectedKeyId}
                    onChange={(e) => setSelectedKeyId(e.target.value)}
                    className="ui-input h-9 min-w-[220px] flex-1 text-[13px]"
                  >
                    {managedKeys.map((k) => (
                      <option key={k.id} value={k.id}>
                        {k.name} ({k.fingerprint})
                      </option>
                    ))}
                  </select>
                  <button
                    type="button"
                    disabled={pushingKey}
                    onClick={pushKey}
                    className="ui-btn ui-btn-primary h-9"
                  >
                    {pushingKey ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <KeyRound className="h-3.5 w-3.5" />}
                    推送公钥（去重 + 校验权限）
                  </button>
                </div>
              )
            ) : (
              <div className="space-y-2">
                <textarea
                  rows={3}
                  value={customPubKey}
                  onChange={(e) => setCustomPubKey(e.target.value)}
                  placeholder="ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA... user@host"
                  className="ui-textarea font-mono text-[12px]"
                />
                <div className="flex justify-end">
                  <button
                    type="button"
                    disabled={pushingKey || !customPubKey.trim()}
                    onClick={pushKey}
                    className="ui-btn ui-btn-primary h-8"
                  >
                    {pushingKey ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <KeyRound className="h-3.5 w-3.5" />}
                    推送公钥
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>
      </Card>

      {/* 3. System Maintenance Actions */}
      <Card
        title="系统维护与日志"
        description="受控内置系统运维指令；具有影响的操作均会二次确认。"
      >
        <div className="flex flex-wrap items-center gap-2">
          <button type="button" disabled={maintBusy !== null} onClick={viewSystemLogs} className="ui-btn">
            {maintBusy === 'logs' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <ScrollText className="h-3.5 w-3.5" />}
            查看系统日志
          </button>
          <button
            type="button"
            disabled={maintBusy !== null}
            onClick={() =>
              runSystemAction(
                'docker_prune',
                '清理 Docker 无用资源',
                '将执行 `docker system prune -f`，清理已停止的容器、悬空镜像、未使用网络和构建缓存（不影响正在运行的容器与数据卷）。',
              )
            }
            className="ui-btn"
          >
            {maintBusy === 'docker_prune' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <HardDrive className="h-3.5 w-3.5" />}
            清理 Docker 缓存
          </button>
          <button
            type="button"
            disabled={maintBusy !== null || isDarwin(host)}
            onClick={() =>
              runSystemAction(
                'journal_vacuum',
                '清理系统日志',
                '将执行 `journalctl --vacuum-time=7d --vacuum-size=200M`，仅保留最近 7 天且不超过 200 MB 的系统日志。',
              )
            }
            className="ui-btn"
          >
            {maintBusy === 'journal_vacuum' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <ScrollText className="h-3.5 w-3.5" />}
            清理 systemd 日志
          </button>
          <button
            type="button"
            disabled={maintBusy !== null}
            onClick={() =>
              runSystemAction(
                'reboot',
                '安全重启机器',
                `确定重启「${host.name} (${host.host})」吗？所有正在运行的服务和 SSH 会话都会短暂中断，等待机器恢复后可点击刷新探测。`,
                true,
              )
            }
            className="ui-btn ml-auto hover:!text-tone-error"
          >
            {maintBusy === 'reboot' ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Power className="h-3.5 w-3.5" />}
            安全重启机器
          </button>
        </div>

        {maintOutput && (
          <div className="mt-4 overflow-hidden rounded-xl border border-hairline">
            <div className="flex items-center justify-between border-b border-hairline-soft bg-surface px-3.5 py-2 text-[12px] font-medium text-ink">
              <span>{maintOutput.title}</span>
              <button
                type="button"
                onClick={() => setMaintOutput(null)}
                aria-label="关闭输出"
                title="关闭输出"
                className="text-muted hover:text-ink"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
            <pre className="max-h-64 overflow-auto bg-canvas p-3.5 font-mono text-[12px] leading-relaxed text-body whitespace-pre-wrap break-all">
              {maintOutput.content}
            </pre>
          </div>
        )}
      </Card>
    </div>
  )
}
