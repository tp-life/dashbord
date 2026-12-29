import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Columns2,
  Copy,
  FolderOpen,
  Grid2x2,
  Maximize,
  Minimize,
  Pencil,
  Rows2,
  Settings,
  Square,
  Terminal,
  TerminalSquare,
  X,
} from 'lucide-react'
import {
  consumePendingRAOpen,
  loadTerminalPrefs,
  RA_OPEN_EVENT,
  openWorkspace,
  raApi,
  saveTerminalPrefs,
  type RAOpenDetail,
} from './api'
import { ConnectDialog } from './ConnectDialog'
import { DEFAULT_DEVICE_WIDTH, DeviceSidebar } from './DeviceSidebar'
import { mergeTerminalPrefs, shouldOneClickConnect } from './prefs'
import { QuickCommandsPanel } from './QuickCommandsPanel'
import { authLostEvent, Dialog, EmptyState, useLiveEvent, useShell } from './runtime'
import { SftpPanel } from './SftpPanel'
import { TerminalPane } from './TerminalPane'
import type { DeviceGroup, DeviceView, NetworkSnapshot, PreparedConnection, RemoteSession, TerminalPreferences } from './types'

type SplitMode = 'single' | 'h2' | 'v2' | 'grid4'

/**
 * 快速终端工作区（方案 §2.2 / §2.3）：
 * - 左侧共享可调宽、可收起设备目录
 * - 顶部会话标签（支持同机同目录多开、重命名、复制为新会话不重放命令、关闭其他标签）
 * - 中央支持 1 / 水平双分屏 / 垂直双分屏 / 四分屏，支持最大化与恢复、全屏隐藏外层导航
 * - 右侧可折叠 SFTP 文件面板（含从目录开终端）与快捷命令面板
 * - 底部路径与状态栏；关闭 tmux 会话时明确区分「脱离保留」与「结束远端任务」
 */
export function TerminalWorkspace({ active }: { active: boolean }) {
  const { notify, confirm } = useShell()
  const [network, setNetwork] = useState<NetworkSnapshot | null>(null)
  const [devices, setDevices] = useState<DeviceView[]>([])
  const [groups, setGroups] = useState<DeviceGroup[]>([])
  const [recentIds, setRecentIds] = useState<string[]>([])
  const [sessions, setSessions] = useState<RemoteSession[]>([])

  // 只保留用户已经打开的失败或退出标签。重新进入页面时不能把历史失败尝试重新打开。
  const openedSessions = useRef(sessions)
  openedSessions.current = sessions

  /** 按 updated（当前终端会话快照）更新状态，无返回值。忽略已关闭标签和迟到的握手回调。 */
  const updateTerminal = useCallback((updated: RemoteSession) => {
    setSessions((prev) => prev.map((item) => {
      if (item.id !== updated.id || item.state === 'ended' || item.state === 'failed') return item
      if ((item.state === 'connected' || item.state === 'resumable') && (updated.state === 'pending_confirm' || updated.state === 'connecting')) return item
      return updated
    }))
  }, [])

  const [sidebarCollapsed, setSidebarCollapsed] = useState(() => window.innerWidth < 900)
  const [sidebarWidth, setSidebarWidth] = useState(DEFAULT_DEVICE_WIDTH)
  const [fullscreen, setFullscreen] = useState(false)

  const [focusedSessionId, setFocusedSessionId] = useState<string>('')
  const [paneSessionIds, setPaneSessionIds] = useState<string[]>([])
  const [splitMode, setSplitMode] = useState<SplitMode>('single')
  const [colSplit, setColSplit] = useState(50)
  const [rowSplit, setRowSplit] = useState(50)
  const [maximizedId, setMaximizedId] = useState<string | null>(null)
  const splitContainerRef = useRef<HTMLDivElement | null>(null)

  const [rightDrawer, setRightDrawer] = useState<'none' | 'files' | 'commands'>('none')
  const [prefs, setPrefs] = useState<TerminalPreferences>(loadTerminalPrefs)
  const [prefsOpen, setPrefsOpen] = useState(false)
  const [latencyMs, setLatencyMs] = useState<number | null>(null)

  // 连接对话框与重命名对话框
  const [connectTarget, setConnectTarget] = useState<{
    device: DeviceView
    purpose: 'terminal' | 'desktop' | 'files'
    initialCwd?: string
    initialPrep?: PreparedConnection | null
  } | null>(null)
  const [renamingSession, setRenamingSession] = useState<RemoteSession | null>(null)
  const [renameDraft, setRenameDraft] = useState('')
  const [closingTmuxSession, setClosingTmuxSession] = useState<RemoteSession | null>(null)

  const sendersRef = useRef<Map<string, (text: string) => void>>(new Map())
  const registerSender = useCallback((sid: string, fn: ((text: string) => void) | null) => {
    if (fn) sendersRef.current.set(sid, fn)
    else sendersRef.current.delete(sid)
  }, [])

  // 列表请求可能因事件并发返回。只应用最后一次，避免旧列表卸载刚建立的终端。
  const listVersion = useRef(0)
  const loadAll = useCallback(async () => {
    const version = ++listVersion.current
    try {
      const [devRes, sessRes] = await Promise.all([raApi.listDevices(), raApi.listSessions()])
      if (version !== listVersion.current) return
      setNetwork(devRes.network)
      setDevices(devRes.devices || [])
      setGroups(devRes.groups || [])
      setRecentIds(devRes.recent_ids || [])
      const termList = (sessRes.sessions || []).filter((s) => {
        if (s.purpose !== 'terminal' && s.purpose !== 'files') return false
        if (s.state !== 'ended' && s.state !== 'failed') return true
        // 只允许用户看到本次连接的退出信息。撤权、锁定、主动关闭时仍立即移除终端内容。
        return s.purpose === 'terminal' && (s.state === 'failed' || s.termination_reason === 'remote_exit')
          && openedSessions.current.some((item) => item.id === s.id)
      })
      setSessions(termList)
      setPaneSessionIds((prev) => {
        const live = prev.filter((id) => termList.some((s) => s.id === id))
        if (live.length === 0 && termList.length > 0) return [termList[0].id]
        return live
      })
      setFocusedSessionId((cur) => {
        if (cur && termList.some((s) => s.id === cur)) return cur
        return termList[0]?.id || ''
      })
    } catch {
      // ignore
    }
  }, [])

  const loadPrefs = useCallback(async () => {
    try {
      const res = await raApi.getPreferences()
      if (res?.terminal) {
        setPrefs(res.terminal)
        saveTerminalPrefs(res.terminal, false)
      }
    } catch {
      // 保留本地缓存
    }
  }, [])

  useEffect(() => {
    if (active) {
      void loadAll()
      void loadPrefs()
    }
  }, [active, loadAll, loadPrefs])

  // 面板锁定或注销时立即清空界面终端会话、设备与弹窗敏感态（方案 §4.1）。
  useEffect(() => {
    const onAuthLost = () => {
      ++listVersion.current
      setSessions([])
      setPaneSessionIds([])
      setFocusedSessionId('')
      setMaximizedId(null)
      setDevices([])
      setConnectTarget(null)
      setClosingTmuxSession(null)
    }
    const evName = authLostEvent()
    window.addEventListener(evName, onAuthLost)
    return () => window.removeEventListener(evName, onAuthLost)
  }, [])

  useLiveEvent((ev) => {
    if (!active) return
    if (ev.type === 'remote-access.changed' || ev.type === 'remote-access.session_changed' || ev.type === 'tailscale.changed') {
      void loadAll()
    }
    if (ev.type === 'preferences.changed' || ev.type === 'remote-access.changed') {
      void loadPrefs()
    }
  })

  // 一键直连（当默认档案完整且满足 can_one_click_connect 时跳过弹窗；按住 Alt 或点击配置则强制展开弹窗）
  const initiateConnect = useCallback(
    async (
      device: DeviceView,
      purpose: 'terminal' | 'desktop' | 'files',
      opts?: { forceDialog?: boolean; initialCwd?: string },
    ) => {
      if (opts?.forceDialog) {
        setConnectTarget({ device, purpose, initialCwd: opts.initialCwd })
        return
      }
      try {
        const prep = await raApi.prepareConnection({
          device_id: device.id,
          purpose,
          use_tmux: purpose === 'terminal' ? prefs.defaultTmux : undefined,
        })
        if (shouldOneClickConnect(prep, false)) {
          try {
            const requestId = `req-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
            const sess = await raApi.createSession({
              prepare_id: prep.prepare_id,
              request_id: requestId,
              username: prep.username,
              domain: prep.domain || '',
              port: prep.port,
              auth_type: prep.auth_type,
              host_ref_id: prep.host_ref_id || '',
              ssh_key_ref_id: prep.ssh_key_ref_id || '',
              key_path: prep.local_key_path || '',
              open_mode: prep.open_mode,
              use_tmux: prep.use_tmux,
              tmux_session_name: prep.tmux_session_name || '',
              read_only: prep.read_only,
              initial_cwd: opts?.initialCwd || '',
              remember_profile: false,
              save_credential: false,
            })
            ++listVersion.current
            setSessions((prev) => (prev.some((x) => x.id === sess.id) ? prev : [...prev, sess]))
            setFocusedSessionId(sess.id)
            if (sess.purpose === 'files') {
              setRightDrawer('files')
            } else {
              setPaneSessionIds((prev) => {
                if (prev.includes(sess.id)) return prev
                const maxPanes = splitMode === 'single' ? 1 : splitMode === 'grid4' ? 4 : 2
                if (prev.length < maxPanes) return [...prev, sess.id]
                return [...prev.slice(0, maxPanes - 1), sess.id]
              })
            }
            return
          } catch (e: any) {
            // 直连失败（如指纹变化、凭据失效）自动回退到连接向导供用户核实
            notify(e.message || '直连失败，已打开连接向导', true)
            // 直连失败时准备许可可能已消费，向导重新读取封存状态和新许可。
            setConnectTarget({ device, purpose, initialCwd: opts?.initialCwd })
            return
          }
        }
        setConnectTarget({ device, purpose, initialCwd: opts?.initialCwd, initialPrep: prep })
      } catch {
        setConnectTarget({ device, purpose, initialCwd: opts?.initialCwd })
      }
    },
    [notify, prefs.defaultTmux, splitMode],
  )

  // 定期测量当前聚焦终端会话的往返延迟，展示在底部连接质量栏。
  useEffect(() => {
    if (!active || !focusedSessionId) {
      setLatencyMs(null)
      return
    }
    let cancelled = false
    const measure = async () => {
      const t0 = performance.now()
      try {
        await raApi.getSession(focusedSessionId)
        if (!cancelled) setLatencyMs(Math.max(1, Math.round(performance.now() - t0)))
      } catch {
        if (!cancelled) setLatencyMs(null)
      }
    }
    void measure()
    const timer = window.setInterval(() => void measure(), 15000)
    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [active, focusedSessionId])

  // 响应来自节点列表、首页或搜索的打开动作（含未访问组网页时的冷启动队列）
  useEffect(() => {
    if (!active) return
    const handleDetail = (detail: RAOpenDetail | null) => {
      if (!detail || (detail.purpose !== 'terminal' && detail.purpose !== 'files')) return
      if (detail.sessionId) {
        setFocusedSessionId(detail.sessionId)
        if (detail.purpose === 'files') {
          setRightDrawer('files')
          return
        }
        setPaneSessionIds((prev) => (prev.includes(detail.sessionId!) ? prev : [detail.sessionId!, ...prev].slice(0, 4)))
        return
      }
      const dev = devices.find((d) => d.id === detail.deviceId)
      if (dev) {
        void initiateConnect(dev, detail.purpose, detail)
      } else {
        raApi.listDevices().then((res) => {
          const found = (res.devices || []).find((d) => d.id === detail.deviceId)
          if (found) void initiateConnect(found, detail.purpose, detail)
        })
      }
    }
    if (active) {
      const pending = consumePendingRAOpen(['terminal', 'files'])
      if (pending) handleDetail(pending)
    }
    const onOpen = (e: Event) => {
      const detail = (e as CustomEvent<RAOpenDetail>).detail
      // 同步消费冷启动队列，避免重复触发
      consumePendingRAOpen(['terminal', 'files'])
      handleDetail(detail)
    }
    window.addEventListener(RA_OPEN_EVENT, onOpen)
    return () => window.removeEventListener(RA_OPEN_EVENT, onOpen)
  }, [active, devices, initiateConnect])

  const handleConnected = (sess: RemoteSession) => {
    ++listVersion.current
    setSessions((prev) => (prev.some((x) => x.id === sess.id) ? prev : [...prev, sess]))
    setFocusedSessionId(sess.id)
    if (sess.purpose === 'files') {
      setRightDrawer('files')
    } else {
      setPaneSessionIds((prev) => {
        if (prev.includes(sess.id)) return prev
        const maxPanes = splitMode === 'single' ? 1 : splitMode === 'grid4' ? 4 : 2
        if (prev.length < maxPanes) return [...prev, sess.id]
        return [...prev.slice(0, maxPanes - 1), sess.id]
      })
    }
  }

  const finishCloseSession = async (sess: RemoteSession, killTmux: boolean) => {
    await raApi.closeSession(sess.id, killTmux)
    ++listVersion.current
    setSessions((prev) => prev.filter((x) => x.id !== sess.id))
    setPaneSessionIds((prev) => prev.filter((id) => id !== sess.id))
    setClosingTmuxSession(null)
    notify(killTmux ? `已结束远端 tmux 会话 ${sess.tmux_session || sess.title}` : `已关闭会话 ${sess.title}${sess.use_tmux ? '（远端 tmux 任务已保留）' : ''}`)
  }

  const closeSessionWithPrompt = (sess: RemoteSession) => {
    if (sess.state !== 'ended' && sess.state !== 'failed' && sess.use_tmux && sess.tmux_session) {
      setClosingTmuxSession(sess)
      return
    }
    void finishCloseSession(sess, false)
  }

  const closeOtherSessions = (keepId: string) => {
    const others = sessions.filter((s) => s.id !== keepId)
    if (others.length === 0) return
    confirm({
      title: `关闭其他 ${others.length} 个会话`,
      description: '将断开其他终端标签（tmux 远端会话仅脱离不销毁）。',
      confirmLabel: '全部关闭',
      danger: true,
      onConfirm: async () => {
        await Promise.all(others.map((s) => raApi.closeSession(s.id, false)))
        setSessions((prev) => prev.filter((s) => s.id === keepId))
        setPaneSessionIds([keepId])
        setFocusedSessionId(keepId)
      },
    })
  }

  const duplicateSession = (sess: RemoteSession) => {
    const dev = devices.find((d) => d.id === sess.device_id)
    if (!dev) {
      notify('找不到原设备，请从左侧目录重新打开', true)
      return
    }
    // 复制为全新会话（绝不重放历史命令）
    setConnectTarget({ device: dev, purpose: 'terminal' })
  }

  const renameSession = async () => {
    if (!renamingSession || !renameDraft.trim()) return
    try {
      const updated = await raApi.updateSession(renamingSession.id, { title: renameDraft.trim() })
      setSessions((prev) => prev.map((s) => (s.id === updated.id ? updated : s)))
      setRenamingSession(null)
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const focusedSession = useMemo(() => sessions.find((s) => s.id === focusedSessionId) || sessions[0] || null, [sessions, focusedSessionId])
  const visiblePanes = useMemo(() => {
    const termSessions = sessions.filter((s) => s.purpose === 'terminal')
    if (maximizedId) {
      const m = termSessions.find((s) => s.id === maximizedId)
      return m ? [m] : []
    }
    const maxPanes = splitMode === 'single' ? 1 : splitMode === 'grid4' ? 4 : 2
    const ids = paneSessionIds.filter((id) => termSessions.some((s) => s.id === id))
    const list: RemoteSession[] = ids.slice(0, maxPanes).map((id) => termSessions.find((s) => s.id === id)!).filter(Boolean)
    if (list.length === 0 && focusedSession && focusedSession.purpose === 'terminal') {
      return [focusedSession]
    }
    return list
  }, [sessions, paneSessionIds, splitMode, maximizedId, focusedSession])

  const openTabInPane = (sess: RemoteSession) => {
    setFocusedSessionId(sess.id)
    if (sess.purpose === 'files') {
      setRightDrawer('files')
      return
    }
    if (maximizedId && maximizedId !== sess.id) setMaximizedId(sess.id)
    setPaneSessionIds((prev) => {
      if (prev.includes(sess.id)) return prev
      const maxPanes = splitMode === 'single' ? 1 : splitMode === 'grid4' ? 4 : 2
      if (maxPanes === 1) return [sess.id]
      if (prev.length < maxPanes) return [...prev, sess.id]
      return [...prev.slice(0, maxPanes - 1), sess.id]
    })
  }

  const startSplitDrag = (axis: 'col' | 'row') => (e: React.MouseEvent) => {
    e.preventDefault()
    const el = splitContainerRef.current
    if (!el) return
    const rect = el.getBoundingClientRect()
    const onMove = (ev: MouseEvent) => {
      if (axis === 'col') {
        const pct = ((ev.clientX - rect.left) / Math.max(1, rect.width)) * 100
        setColSplit(Math.max(20, Math.min(80, pct)))
      } else {
        const pct = ((ev.clientY - rect.top) / Math.max(1, rect.height)) * 100
        setRowSplit(Math.max(20, Math.min(80, pct)))
      }
    }
    const onUp = () => {
      window.removeEventListener('mousemove', onMove)
      window.removeEventListener('mouseup', onUp)
    }
    window.addEventListener('mousemove', onMove)
    window.addEventListener('mouseup', onUp)
  }

  const effectiveTermPrefsFor = useCallback(
    (sess: RemoteSession): TerminalPreferences => {
      if (!sess.profile_id) return prefs
      const dev = devices.find((d) => d.id === sess.device_id)
      const prof = dev?.profiles?.find((p) => p.id === sess.profile_id)
      return mergeTerminalPrefs(prefs, prof?.preferences)
    },
    [devices, prefs],
  )

  const multiPaneActive = !maximizedId && splitMode !== 'single' && visiblePanes.length > 1
  const gridStyle: React.CSSProperties | undefined = !multiPaneActive
    ? undefined
    : splitMode === 'h2'
      ? { gridTemplateColumns: `${colSplit}% ${100 - colSplit}%`, gridTemplateRows: '1fr' }
      : splitMode === 'v2'
        ? { gridTemplateColumns: '1fr', gridTemplateRows: `${rowSplit}% ${100 - rowSplit}%` }
        : { gridTemplateColumns: `${colSplit}% ${100 - colSplit}%`, gridTemplateRows: `${rowSplit}% ${100 - rowSplit}%` }

  const updatePrefs = (next: TerminalPreferences) => {
    setPrefs(next)
    saveTerminalPrefs(next)
  }

  return (
    <div
      className={
        fullscreen
          ? 'fixed inset-0 z-[80] flex h-screen w-screen flex-col bg-canvas'
          : 'flex h-full min-h-0 min-w-0 w-full flex-col overflow-hidden bg-canvas'
      }
    >
      <div className="flex min-h-0 flex-1 overflow-hidden">
        {/* 左侧共享设备目录 */}
        {!fullscreen && (
          <DeviceSidebar
            mode="terminal"
            devices={devices}
            groups={groups}
            recentIds={recentIds}
            selectedDeviceId={focusedSession?.device_id}
            collapsed={sidebarCollapsed}
            width={sidebarWidth}
            onToggleCollapse={() => setSidebarCollapsed((v) => !v)}
            onWidthChange={setSidebarWidth}
            onConnect={(dev, purpose, opts) => purpose === 'desktop'
              ? openWorkspace({ deviceId: dev.id, purpose, ...opts })
              : void initiateConnect(dev, purpose, opts)}
            onRefresh={() => void loadAll()}
          />
        )}

        {/* 中央会话标签 + 分屏画布 */}
        <div className="flex min-w-0 flex-1 flex-col overflow-hidden">
          {/* 顶部会话标签与布局控制栏 */}
          <div className="flex shrink-0 items-center justify-between gap-2 border-b border-hairline-soft bg-surface/70 px-2.5 py-1.5">
            <div className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto">
              {sessions.map((s) => {
                const isActive = focusedSession?.id === s.id
                return (
                  <div
                    key={s.id}
                    className={`group flex shrink-0 items-center gap-1.5 rounded-md border px-2 py-1 text-xs transition ${
                      isActive ? 'border-primary/60 bg-canvas text-ink font-medium' : 'border-transparent bg-surface-sunken/70 text-muted hover:text-ink'
                    }`}
                  >
                    <button type="button" onClick={() => openTabInPane(s)} className="flex items-center gap-1.5">
                      {s.purpose === 'files' ? <FolderOpen className="h-3.5 w-3.5 text-amber-500" /> : <Terminal className="h-3.5 w-3.5 text-tone-ok" />}
                      <span className="max-w-[140px] truncate">{s.title}</span>
                    </button>
                    <button
                      type="button"
                      onClick={() => {
                        setRenamingSession(s)
                        setRenameDraft(s.title)
                      }}
                      className="rounded p-0.5 opacity-0 group-hover:opacity-100 hover:bg-surface-strong"
                      title="重命名标签"
                    >
                      <Pencil className="h-3 w-3" />
                    </button>
                    <button
                      type="button"
                      onClick={() => duplicateSession(s)}
                      className="rounded p-0.5 opacity-0 group-hover:opacity-100 hover:bg-surface-strong"
                      title="复制为新会话（不重放命令）"
                    >
                      <Copy className="h-3 w-3" />
                    </button>
                    <button
                      type="button"
                      onClick={() => closeSessionWithPrompt(s)}
                      className="rounded p-0.5 text-muted hover:text-tone-error"
                      title="断开并关闭"
                    >
                      <X className="h-3 w-3" />
                    </button>
                  </div>
                )
              })}
              {sessions.length > 1 && focusedSession && (
                <button
                  type="button"
                  onClick={() => closeOtherSessions(focusedSession.id)}
                  className="ml-1 shrink-0 text-[11px] text-muted hover:text-ink"
                >
                  关闭其他
                </button>
              )}
            </div>

            <div className="flex shrink-0 items-center gap-1">
              {/* 分屏切换（最多四分屏） */}
              <div className="hidden items-center rounded-md border border-hairline-soft bg-surface-sunken p-0.5 sm:flex">
                {(
                  [
                    ['single', Square, '单窗格'],
                    ['h2', Columns2, '左右双分屏'],
                    ['v2', Rows2, '上下双分屏'],
                    ['grid4', Grid2x2, '四分屏'],
                  ] as const
                ).map(([m, Icon, tip]) => (
                  <button
                    key={m}
                    type="button"
                    onClick={() => {
                      setSplitMode(m)
                      setMaximizedId(null)
                    }}
                    className={`rounded p-1 ${splitMode === m ? 'bg-canvas text-primary shadow-xs' : 'text-muted hover:text-ink'}`}
                    title={tip}
                  >
                    <Icon className="h-3.5 w-3.5" />
                  </button>
                ))}
              </div>

              <button
                type="button"
                disabled={!focusedSession}
                onClick={() => setRightDrawer((d) => (d === 'files' ? 'none' : 'files'))}
                className={`ui-btn h-7 px-2 text-xs ${rightDrawer === 'files' ? 'ui-btn-primary' : ''}`}
                title="右侧 SFTP 文件面板"
              >
                <FolderOpen className="h-3.5 w-3.5" />
                <span className="hidden sm:inline">文件</span>
              </button>
              <button
                type="button"
                disabled={!focusedSession}
                onClick={() => setRightDrawer((d) => (d === 'commands' ? 'none' : 'commands'))}
                className={`ui-btn h-7 px-2 text-xs ${rightDrawer === 'commands' ? 'ui-btn-primary' : ''}`}
                title="快捷命令面板"
              >
                <TerminalSquare className="h-3.5 w-3.5" />
                <span className="hidden sm:inline">命令</span>
              </button>
              <button type="button" onClick={() => setPrefsOpen(true)} className="ui-icon-btn h-7 w-7" title="终端偏好设置">
                <Settings className="h-3.5 w-3.5" />
              </button>
              <button
                type="button"
                onClick={() => setFullscreen((v) => !v)}
                className="ui-icon-btn h-7 w-7"
                title={fullscreen ? '退出全屏' : '全屏专注终端'}
              >
                {fullscreen ? <Minimize className="h-3.5 w-3.5" /> : <Maximize className="h-3.5 w-3.5" />}
              </button>
            </div>
          </div>

          {/* 中央操作区 + 右侧文件/命令抽屉 */}
          <div className="flex min-h-0 flex-1 overflow-hidden">
            <div className="min-w-0 flex-1 p-2">
              {visiblePanes.length === 0 ? (
                <div className="flex h-full items-center justify-center">
                  <EmptyState
                    icon={Terminal}
                    title={network?.connected ? '从左侧选择任意设备打开快速终端' : '组网尚未连接'}
                    description={
                      network?.connected
                        ? '支持未纳管 Ubuntu/Linux/macOS 节点直接发起 Tailscale SSH 或普通 SSH，同目录可多开并支持四分屏与断网续接。'
                        : '接入 Tailscale 后即可直接连接设备；未接入时仍可管理 FRP 与查看连接记录。'
                    }
                  />
                </div>
              ) : (
                <div ref={splitContainerRef} className="relative grid h-full min-h-0 gap-2" style={gridStyle}>
                  {visiblePanes.map((sess) => (
                    <TerminalPane
                      key={sess.id}
                      session={sess}
                      prefs={effectiveTermPrefsFor(sess)}
                      focused={active && focusedSession?.id === sess.id}
                      maximized={maximizedId === sess.id}
                      canSplitClose={visiblePanes.length > 1 || Boolean(maximizedId)}
                      onFocus={() => setFocusedSessionId(sess.id)}
                      onToggleMaximize={() => setMaximizedId((cur) => (cur === sess.id ? null : sess.id))}
                      onClosePane={() => {
                        setMaximizedId(null)
                        setPaneSessionIds((prev) => prev.filter((id) => id !== sess.id))
                      }}
                      onCancelPending={async () => {
                        try {
                          await raApi.closeSession(sess.id, false)
                        } catch {
                          // ignore
                        }
                        setSessions((prev) => prev.filter((x) => x.id !== sess.id))
                        setPaneSessionIds((prev) => prev.filter((id) => id !== sess.id))
                        setMaximizedId((cur) => (cur === sess.id ? null : cur))
                        notify('已取消等待并释放后端连接')
                      }}
                      onSessionUpdate={updateTerminal}
                      onRetry={() => duplicateSession(sess)}
                      registerSender={registerSender}
                    />
                  ))}
                  {multiPaneActive && (splitMode === 'h2' || splitMode === 'grid4') && (
                    <div
                      onMouseDown={startSplitDrag('col')}
                      style={{ left: `calc(${colSplit}% - 3px)` }}
                      className="absolute top-0 bottom-0 z-10 w-1.5 cursor-col-resize rounded hover:bg-primary/40"
                      title="拖动调整左右分屏比例"
                    />
                  )}
                  {multiPaneActive && (splitMode === 'v2' || splitMode === 'grid4') && (
                    <div
                      onMouseDown={startSplitDrag('row')}
                      style={{ top: `calc(${rowSplit}% - 3px)` }}
                      className="absolute left-0 right-0 z-10 h-1.5 cursor-row-resize rounded hover:bg-primary/40"
                      title="拖动调整上下分屏比例"
                    />
                  )}
                </div>
              )}
            </div>

            {rightDrawer !== 'none' && focusedSession && (
              <div className="w-[320px] shrink-0 border-l border-hairline-soft bg-surface/40">
                {rightDrawer === 'files' ? (
                  <SftpPanel
                    sessionId={focusedSession.id}
                    onOpenTerminalInDir={(cwd) => {
                      const dev = devices.find((d) => d.id === focusedSession.device_id)
                      if (dev) setConnectTarget({ device: dev, purpose: 'terminal', initialCwd: cwd })
                    }}
                  />
                ) : (
                  <QuickCommandsPanel
                    disabled={focusedSession.purpose !== 'terminal'}
                    onSendCommand={(cmd) => {
                      const fn = sendersRef.current.get(focusedSession.id)
                      if (fn) fn(cmd)
                      else notify('当前终端尚未连接就绪', true)
                    }}
                  />
                )}
              </div>
            )}
          </div>

          {/* 底部路径与连接状态栏 */}
          <div className="flex shrink-0 items-center justify-between gap-2 border-t border-hairline-soft bg-surface/60 px-3 py-1 text-[11px] text-muted">
            <div className="truncate font-mono">
              {focusedSession
                ? `路径：${focusedSession.route.exec_label || '本机'} → ${focusedSession.route.target_addr}:${focusedSession.route.target_port} → ${focusedSession.username || '-'}`
                : network?.where
                  ? `执行位置：${network.where} · ${network.backend_state}`
                  : '就绪'}
            </div>
            <div className="shrink-0">
              {focusedSession
                ? `协议 ${focusedSession.protocol.toUpperCase()} · 状态 ${focusedSession.state}${latencyMs !== null ? ` · 延迟 ${latencyMs}ms` : ''}`
                : `${devices.filter((d) => d.online).length}/${devices.length} 在线`}
            </div>
          </div>
        </div>
      </div>

      {/* 连接向导弹窗 */}
      <ConnectDialog
        open={active && Boolean(connectTarget)}
        device={connectTarget?.device || null}
        purpose={connectTarget?.purpose || 'terminal'}
        initialCwd={connectTarget?.initialCwd}
        initialPrep={connectTarget?.initialPrep}
        onClose={() => setConnectTarget(null)}
        onConnected={handleConnected}
      />

      {/* tmux 关闭三选一弹窗：取消 / 仅脱离保留远端任务 / 彻底结束远端 tmux */}
      <Dialog
        open={active && Boolean(closingTmuxSession)}
        title={`关闭 tmux 终端 · ${closingTmuxSession?.title || ''}`}
        description={`该终端绑定了远端 tmux 会话「${closingTmuxSession?.tmux_session || ''}」。请选择仅脱离（下次可重新附着）或彻底终止远端 tmux 任务。`}
        onClose={() => setClosingTmuxSession(null)}
        footer={
          <>
            <button type="button" onClick={() => setClosingTmuxSession(null)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button
              type="button"
              onClick={() => closingTmuxSession && void finishCloseSession(closingTmuxSession, false)}
              className="ui-btn ui-btn-primary"
            >
              仅脱离（保留远端任务）
            </button>
            <button
              type="button"
              onClick={() => closingTmuxSession && void finishCloseSession(closingTmuxSession, true)}
              className="ui-btn text-tone-error"
            >
              彻底结束远端 tmux
            </button>
          </>
        }
      >
        <div className="text-xs text-muted">
          提示：点击「仅脱离」只会关闭本地连接与窗口，远端服务器上的 tmux 会话及其中的前台进程会继续运行；点击「彻底结束」会向远端执行 <code className="font-mono">tmux kill-session</code>。
        </div>
      </Dialog>

      {/* 重命名标签 */}
      <Dialog
        open={active && Boolean(renamingSession)}
        title="重命名终端标签"
        onClose={() => setRenamingSession(null)}
        footer={
          <>
            <button type="button" onClick={() => setRenamingSession(null)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" onClick={() => void renameSession()} className="ui-btn ui-btn-primary">
              保存
            </button>
          </>
        }
      >
        <input value={renameDraft} onChange={(e) => setRenameDraft(e.target.value)} className="ui-input w-full" autoFocus />
      </Dialog>

      {/* 终端偏好设置 */}
      <Dialog open={active && prefsOpen} title="快速终端偏好" onClose={() => setPrefsOpen(false)}>
        <div className="space-y-3 text-[13px]">
          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="mb-1 block text-xs text-muted">配色主题</label>
              <select
                value={prefs.theme}
                onChange={(e) => updatePrefs({ ...prefs, theme: e.target.value as TerminalPreferences['theme'] })}
                className="ui-input w-full"
              >
                <option value="auto">跟随系统</option>
                <option value="dark">深色 Slate</option>
                <option value="light">浅色 Paper</option>
                <option value="nord">Nord</option>
                <option value="monokai">Monokai</option>
              </select>
            </div>
            <div>
              <label className="mb-1 block text-xs text-muted">光标样式</label>
              <select
                value={prefs.cursorStyle}
                onChange={(e) => updatePrefs({ ...prefs, cursorStyle: e.target.value as TerminalPreferences['cursorStyle'] })}
                className="ui-input w-full"
              >
                <option value="block">方块 (Block)</option>
                <option value="underline">下划线 (Underline)</option>
                <option value="bar">竖线 (Bar)</option>
              </select>
            </div>
            <div>
              <label className="mb-1 block text-xs text-muted">字号 ({prefs.fontSize}px)</label>
              <input
                type="number"
                min={10}
                max={22}
                value={prefs.fontSize}
                onChange={(e) => updatePrefs({ ...prefs, fontSize: Number(e.target.value) || 13 })}
                className="ui-input w-full"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs text-muted">行高</label>
              <input
                type="number"
                step={0.05}
                min={1.0}
                max={1.8}
                value={prefs.lineHeight}
                onChange={(e) => updatePrefs({ ...prefs, lineHeight: Number(e.target.value) || 1.25 })}
                className="ui-input w-full"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs text-muted">滚动行数</label>
              <input
                type="number"
                min={500}
                max={50000}
                step={500}
                value={prefs.scrollback}
                onChange={(e) => updatePrefs({ ...prefs, scrollback: Number(e.target.value) || 5000 })}
                className="ui-input w-full"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs text-muted">保活心跳 (秒，0=关闭)</label>
              <input
                type="number"
                min={0}
                max={300}
                value={prefs.keepaliveSeconds ?? 25}
                onChange={(e) => updatePrefs({ ...prefs, keepaliveSeconds: Math.max(0, Number(e.target.value) || 0) })}
                className="ui-input w-full"
              />
            </div>
          </div>
          <div>
            <label className="mb-1 block text-xs text-muted">字体栈</label>
            <input
              value={prefs.fontFamily}
              onChange={(e) => updatePrefs({ ...prefs, fontFamily: e.target.value })}
              className="ui-input w-full font-mono text-xs"
            />
          </div>
          <div className="space-y-1.5 text-xs">
            <label className="flex cursor-pointer items-center gap-2">
              <input
                type="checkbox"
                checked={prefs.copyOnSelect}
                onChange={(e) => updatePrefs({ ...prefs, copyOnSelect: e.target.checked })}
              />
              <span>选中即复制到剪贴板</span>
            </label>
            <label className="flex cursor-pointer items-center gap-2">
              <input
                type="checkbox"
                checked={prefs.rightClickPaste}
                onChange={(e) => updatePrefs({ ...prefs, rightClickPaste: e.target.checked })}
              />
              <span>右键直接粘贴</span>
            </label>
            <label className="flex cursor-pointer items-center gap-2">
              <input
                type="checkbox"
                checked={prefs.defaultTmux}
                onChange={(e) => updatePrefs({ ...prefs, defaultTmux: e.target.checked })}
              />
              <span>新建终端默认建议启用远端 tmux</span>
            </label>
          </div>
        </div>
      </Dialog>
    </div>
  )
}
