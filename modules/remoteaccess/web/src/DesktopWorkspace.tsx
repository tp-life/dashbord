import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Camera,
  Clipboard,
  Download,
  ExternalLink,
  Eye,
  EyeOff,
  FolderOpen,
  Hand,
  KeyRound,
  Keyboard,
  Loader2,
  Maximize,
  Minimize,
  Monitor,
  MousePointerClick,
  RefreshCw,
  Settings,
  Trash2,
  Upload,
  Volume2,
  VolumeX,
  X,
} from 'lucide-react'
import { consumePendingRAOpen, openWorkspace, loadDesktopPrefs, RA_BASE, RA_OPEN_EVENT, raApi, saveDesktopPrefs, type RAOpenDetail } from './api'
import { ConnectDialog } from './ConnectDialog'
import { DEFAULT_DEVICE_WIDTH, DeviceSidebar } from './DeviceSidebar'
import { mergeDesktopPrefs, shouldOneClickConnect } from './prefs'
import { authLostEvent, Dialog, EmptyState, formatBytes, Notice, Pill, Segmented, useLiveEvent, useShell } from './runtime'
import type { DesktopCanvasHandle } from './VncCanvas'
import type { DesktopPreferences, DeviceGroup, DeviceView, DriveEntry, NativeLaunchDescriptor, PreparedConnection, RemoteSession } from './types'

const VncCanvas = lazy(() => import('./VncCanvas').then((m) => ({ default: m.VncCanvas })))
const RdpCanvas = lazy(() => import('./RdpCanvas').then((m) => ({ default: m.RdpCanvas })))

/**
 * 远程桌面工作区（方案 §2.2 / §2.3 / §3.1）：
 * - 共享可调宽、可收起设备面板
 * - 集成官方 @novnc/novnc 与 guacamole-common-js，按需代码分割载入
 * - 支持内嵌 VNC 认证补输弹窗、动态实时只读切换（前后端同步生效）、多组合键、
 *   声音输出开关、移动端虚拟键盘/中文输入桥接、直接触摸/触控板切换、PNG 截图与原生客户端启动
 */
export function DesktopWorkspace({ active }: { active: boolean }) {
  const { notify } = useShell()
  const [devices, setDevices] = useState<DeviceView[]>([])
  const [groups, setGroups] = useState<DeviceGroup[]>([])
  const [recentIds, setRecentIds] = useState<string[]>([])
  const [sessions, setSessions] = useState<RemoteSession[]>([])
  const [activeId, setActiveId] = useState('')
  const [vncPasswords, setVncPasswords] = useState<Record<string, string>>({})

  const [sidebarCollapsed, setSidebarCollapsed] = useState(() => window.innerWidth < 900)
  const [sidebarWidth, setSidebarWidth] = useState(DEFAULT_DEVICE_WIDTH)
  const [fullscreen, setFullscreen] = useState(false)
  const [toolbarVisible, setToolbarVisible] = useState(true)
  const [prefs, setPrefs] = useState<DesktopPreferences>(loadDesktopPrefs)

  const [connState, setConnState] = useState<Record<string, { state: string; msg?: string }>>({})
  const [latencyMs, setLatencyMs] = useState<number | null>(null)
  const [allowAutoClipboard, setAllowAutoClipboard] = useState(false)
  const [connectTarget, setConnectTarget] = useState<{ device: DeviceView; initialPrep?: PreparedConnection | null } | null>(null)
  const [nativeLaunch, setNativeLaunch] = useState<NativeLaunchDescriptor | null>(null)
  const [clipboardOpen, setClipboardOpen] = useState(false)
  const [clipSendText, setClipSendText] = useState('')
  const [clipRecvText, setClipRecvText] = useState('')
  const [clipRecvImage, setClipRecvImage] = useState('')
  const [driveOpen, setDriveOpen] = useState(false)
  const [driveEntries, setDriveEntries] = useState<DriveEntry[]>([])
  const [driveError, setDriveError] = useState('')
  const [driveBusy, setDriveBusy] = useState(false)
  const [prefsOpen, setPrefsOpen] = useState(false)
  const lastClipSentRef = useRef('')
  const toolbarHideTimerRef = useRef<number | null>(null)

  // VNC 实时凭据补输弹窗（noVNC credentialsrequired 触发）
  // 后台桌面也可能发起认证。按会话隔离询问，防止多个握手相互覆盖或把凭据送到错误的连接。
  const [prompts, setPrompts] = useState<Record<string, string[]>>({})
  const vncCredPrompt = prompts[activeId]
  useEffect(() => {
    setVncCredUser(sessions.find((item) => item.id === activeId)?.username || '')
    setVncCredPass('')
  }, [activeId, vncCredPrompt])
  const [vncCredUser, setVncCredUser] = useState('')
  const [vncCredPass, setVncCredPass] = useState('')

  // 移动端/中文 IME 虚拟键盘输入弹框
  const [imeOpen, setImeOpen] = useState(false)
  const [imeText, setImeText] = useState('')

  const canvasRef = useRef<DesktopCanvasHandle | null>(null)

  // 列表请求可能因事件并发返回。只应用最后一次，避免旧列表卸载刚建立的画布。
  const listVersion = useRef(0)
  const loadAll = useCallback(async () => {
    const version = ++listVersion.current
    try {
      const [devRes, sessRes] = await Promise.all([raApi.listDevices(), raApi.listSessions()])
      if (version !== listVersion.current) return
      setDevices(devRes.devices || [])
      setGroups(devRes.groups || [])
      setRecentIds(devRes.recent_ids || [])
      const deskList = (sessRes.sessions || []).filter(
        (s) => s.purpose === 'desktop' && s.state !== 'connecting' && s.state !== 'ended' && s.state !== 'failed',
      )
      // 会话中心、其他标签或撤权也能结束桌面，及时释放相应的浏览器临时认证材料。
      const liveIds = new Set(deskList.map((item) => item.id))
      setVncPasswords((prev) => Object.fromEntries(Object.entries(prev).filter(([id]) => liveIds.has(id))))
      setPrompts((prev) => Object.fromEntries(Object.entries(prev).filter(([id]) => liveIds.has(id))))
      setSessions(deskList)
      setActiveId((cur) => (cur && deskList.some((s) => s.id === cur) ? cur : deskList[0]?.id || ''))
    } catch {
      // ignore
    }
  }, [])

  const loadPrefsAndPolicy = useCallback(async () => {
    try {
      const [prefRes, polRes] = await Promise.all([
        raApi.getPreferences().catch(() => null),
        raApi.getPolicy().catch(() => null),
      ])
      if (prefRes?.desktop) {
        setPrefs(prefRes.desktop)
        saveDesktopPrefs(prefRes.desktop, false)
      }
      if (polRes) {
        setAllowAutoClipboard(Boolean(polRes.allow_auto_clipboard))
      }
    } catch {
      // ignore
    }
  }, [])

  useEffect(() => {
    if (active) {
      void loadAll()
      void loadPrefsAndPolicy()
    }
  }, [active, loadAll, loadPrefsAndPolicy])

  // 面板锁定或注销时立即清空画布会话、内存 VNC 密码、剪贴板与弹窗内容（方案 §4.1）。
  useEffect(() => {
    const onAuthLost = () => {
      ++listVersion.current
      setSessions([])
      setActiveId('')
      setDevices([])
      setVncPasswords({})
      setPrompts({})
      setVncCredPass('')
      setClipSendText('')
      setClipRecvText('')
      setClipRecvImage('')
      setClipboardOpen(false)
      setDriveOpen(false)
      setDriveEntries([])
      setImeText('')
      setImeOpen(false)
      setNativeLaunch(null)
      setConnectTarget(null)
      setLatencyMs(null)
    }
    const evName = authLostEvent()
    window.addEventListener(evName, onAuthLost)
    return () => window.removeEventListener(evName, onAuthLost)
  }, [])

  useLiveEvent((ev) => {
    if (ev.type === 'remote-access.changed' || ev.type === 'remote-access.session_changed') {
      void loadAll()
      void loadPrefsAndPolicy()
    }
    if (ev.type === 'preferences.changed') {
      void loadPrefsAndPolicy()
    }
  })

  const initiateConnect = useCallback(
    async (device: DeviceView, opts?: { forceDialog?: boolean }) => {
      if (opts?.forceDialog) {
        setConnectTarget({ device })
        return
      }
      try {
        const prep = await raApi.prepareConnection({
          device_id: device.id,
          purpose: 'desktop',
          protocol: prefs.defaultProtocol !== 'auto' ? prefs.defaultProtocol : undefined,
          open_mode: prefs.defaultOpenMode,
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
              open_mode: prep.open_mode,
              read_only: prep.read_only,
              quality: prefs.quality,
              remember_profile: false,
              save_credential: false,
            })
            ++listVersion.current
            setSessions((prev) => (prev.some((x) => x.id === sess.id) ? prev : [...prev, sess]))
            setActiveId(sess.id)
            if (sess.open_mode === 'native') {
              const desc = await raApi.launchNative(sess.id)
              setNativeLaunch(desc)
            } else if (prefs.defaultFullscreen) {
              setFullscreen(true)
            }
            return
          } catch (e: any) {
            notify(e.message || '直连失败，已打开连接向导', true)
            setConnectTarget({ device })
            return
          }
        }
        setConnectTarget({ device, initialPrep: prep })
      } catch {
        setConnectTarget({ device })
      }
    },
    [notify, prefs.defaultFullscreen, prefs.defaultOpenMode, prefs.defaultProtocol, prefs.quality],
  )

  useEffect(() => {
    if (!active) return
    const handleDetail = (detail: RAOpenDetail | null) => {
      if (!detail || detail.purpose !== 'desktop') return
      if (detail.sessionId) {
        setActiveId(detail.sessionId)
        return
      }
      const dev = devices.find((d) => d.id === detail.deviceId)
      if (dev) void initiateConnect(dev, detail)
      else {
        raApi.listDevices().then((res) => {
          const found = (res.devices || []).find((d) => d.id === detail.deviceId)
          if (found) void initiateConnect(found, detail)
        })
      }
    }
    if (active) {
      const pending = consumePendingRAOpen(['desktop'])
      if (pending) handleDetail(pending)
    }
    const onOpen = (e: Event) => {
      const detail = (e as CustomEvent<RAOpenDetail>).detail
      consumePendingRAOpen(['desktop'])
      handleDetail(detail)
    }
    window.addEventListener(RA_OPEN_EVENT, onOpen)
    return () => window.removeEventListener(RA_OPEN_EVENT, onOpen)
  }, [active, devices, initiateConnect])

  useEffect(() => {
    if (!fullscreen) {
      setToolbarVisible(true)
      return
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.ctrlKey && e.shiftKey && e.altKey && e.key.toLowerCase() === 't') {
        e.preventDefault()
        setToolbarVisible((v) => !v)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [fullscreen])

  const activeSession = useMemo(() => sessions.find((s) => s.id === activeId) || sessions[0] || null, [sessions, activeId])

  const effectivePrefs = useMemo(() => {
    if (!activeSession?.profile_id) return prefs
    const dev = devices.find((d) => d.id === activeSession.device_id)
    const prof = dev?.profiles?.find((p) => p.id === activeSession.profile_id)
    return mergeDesktopPrefs(prefs, prof?.preferences)
  }, [activeSession, devices, prefs])

  // 连接状态下定期探测往返延迟（ms）并在顶部控制栏展示
  useEffect(() => {
    if (!active || !activeSession || activeSession.open_mode !== 'embedded') {
      setLatencyMs(null)
      return
    }
    let cancelled = false
    const measure = () => {
      raApi
        .probeDevice(activeSession.device_id, {
          protocol: activeSession.protocol,
          port: activeSession.route?.target_port || (activeSession.protocol === 'rdp' ? 3389 : 5900),
          force: true,
        })
        .then((res) => {
          if (!cancelled && res.reachable) setLatencyMs(res.latency_ms)
        })
        .catch(() => {})
    }
    measure()
    const timer = window.setInterval(measure, 25000)
    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [active, activeSession?.id, activeSession?.device_id, activeSession?.protocol, activeSession?.open_mode, activeSession?.route?.target_port])

  // 当本机安全策略允许自动剪贴板且用户启用自动模式时，在窗口聚焦时自动同步本机剪贴板到远端
  const autoClipActive = active && allowAutoClipboard && effectivePrefs.clipboardMode === 'auto' && Boolean(activeSession && !activeSession.read_only)
  useEffect(() => {
    if (!autoClipActive || !active) return
    const syncLocalToRemote = () => {
      if (!navigator.clipboard?.readText) return
      navigator.clipboard
        .readText()
        .then((txt) => {
          if (txt && txt !== lastClipSentRef.current) {
            lastClipSentRef.current = txt
            canvasRef.current?.sendClipboard(txt)
          }
        })
        .catch(() => {})
    }
    window.addEventListener('focus', syncLocalToRemote)
    return () => window.removeEventListener('focus', syncLocalToRemote)
  }, [autoClipActive, active])

  const handleRemoteClipboard = useCallback(
    (txt: string) => {
      setClipRecvText(txt)
      if (allowAutoClipboard && effectivePrefs.clipboardMode === 'auto' && txt && navigator.clipboard?.writeText) {
        lastClipSentRef.current = txt
        void navigator.clipboard.writeText(txt).catch(() => {})
      }
    },
    [allowAutoClipboard, effectivePrefs.clipboardMode],
  )

  const handleConnected = async (sess: RemoteSession, vncPass?: string) => {
    ++listVersion.current
    setSessions((prev) => (prev.some((x) => x.id === sess.id) ? prev : [...prev, sess]))
    setActiveId(sess.id)
    if (sess.open_mode === 'embedded' && prefs.defaultFullscreen) setFullscreen(true)
    if (vncPass) {
      setVncPasswords((m) => ({ ...m, [sess.id]: vncPass }))
    }
    if (sess.open_mode === 'native') {
      try {
        const desc = await raApi.launchNative(sess.id)
        setNativeLaunch(desc)
      } catch (e: any) {
        notify(e.message, true)
      }
    }
  }

  const toggleReadOnly = async (sess: RemoteSession) => {
    try {
      const updated = await raApi.updateSession(sess.id, { read_only: !sess.read_only })
      setSessions((prev) => prev.map((x) => (x.id === updated.id ? updated : x)))
      notify(updated.read_only ? '已切换为只读观看（后端流已实时拦截输入与写入）' : '已恢复交互控制')
    } catch (e: any) {
      notify(e.message, true)
    }
  }

  const closeSession = async (id: string) => {
    await raApi.closeSession(id, false)
    ++listVersion.current
    setActiveId((cur) => cur === id ? sessions.find((desk) => desk.id !== id)?.id || '' : cur)
    setSessions((prev) => prev.filter((x) => x.id !== id))
    setVncPasswords((m) => {
      const cp = { ...m }
      delete cp[id]
      return cp
    })
  }

  const updatePrefs = (next: DesktopPreferences) => {
    setPrefs(next)
    saveDesktopPrefs(next)
  }

  const downloadRdpFile = (desc: NativeLaunchDescriptor) => {
    if (!desc.download_content) return
    const blob = new Blob([desc.download_content], { type: 'application/x-rdp' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = desc.download_file_name || 'remote.rdp'
    a.click()
    URL.revokeObjectURL(url)
  }

  /** 清除当前会话的认证询问与临时口令，无参数、返回值或外部操作。 */
  const dismissPrompt = () => {
    setPrompts(({ [activeId]: _current, ...others }) => others)
    setVncCredPass('')
  }

  const submitVncCreds = () => {
    if (!vncCredPrompt || activeId !== activeSession?.id) return
    canvasRef.current?.submitCredentials({
      username: vncCredUser.trim() || undefined,
      password: vncCredPass,
    })
    setVncPasswords((m) => ({ ...m, [activeId]: vncCredPass }))
    dismissPrompt()
  }

  const curStatus = activeSession ? connState[activeSession.id] : undefined

  return (
    <div
      className={
        fullscreen
          ? 'fixed inset-0 z-[80] flex h-screen w-screen flex-col bg-canvas'
          : 'flex h-full min-h-0 min-w-0 w-full flex-col overflow-hidden bg-canvas'
      }
    >
      <div className="flex min-h-0 flex-1 overflow-hidden">
        {!fullscreen && (
          <DeviceSidebar
            mode="desktop"
            devices={devices}
            groups={groups}
            recentIds={recentIds}
            selectedDeviceId={activeSession?.device_id}
            collapsed={sidebarCollapsed}
            width={sidebarWidth}
            onToggleCollapse={() => setSidebarCollapsed((v) => !v)}
            onWidthChange={setSidebarWidth}
            onConnect={(dev, purpose, opts) => purpose === 'desktop'
              ? void initiateConnect(dev, opts)
              : openWorkspace({ deviceId: dev.id, purpose, ...opts })}
            onRefresh={() => void loadAll()}
          />
        )}

        <div className="relative flex min-w-0 flex-1 flex-col overflow-hidden">
          {!fullscreen && (
            <div className="flex shrink-0 items-center justify-between gap-2 border-b border-hairline-soft bg-surface/70 px-2.5 py-1.5">
              <div className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto">
                {sessions.map((s) => (
                  <div
                    key={s.id}
                    className={`flex shrink-0 items-center gap-1.5 rounded-md border px-2 py-1 text-xs ${
                      activeSession?.id === s.id ? 'border-primary/60 bg-canvas font-medium text-ink' : 'border-transparent bg-surface-sunken/70 text-muted'
                    }`}
                  >
                    <button type="button" onClick={() => setActiveId(s.id)} className="flex items-center gap-1.5">
                      <Monitor className="h-3.5 w-3.5 text-sky-500" />
                      <span className="max-w-[140px] truncate">{s.title}</span>
                      <span className="font-mono text-[10px] uppercase text-muted">{s.protocol}</span>
                    </button>
                    <button type="button" onClick={() => void closeSession(s.id)} className="rounded p-0.5 text-muted hover:text-tone-error">
                      <X className="h-3 w-3" />
                    </button>
                  </div>
                ))}
              </div>
              <button type="button" onClick={() => setPrefsOpen(true)} className="ui-icon-btn h-7 w-7" title="桌面偏好">
                <Settings className="h-3.5 w-3.5" />
              </button>
            </div>
          )}

          <div className="relative min-h-0 flex-1 overflow-hidden bg-[#0b0e14]">
            {fullscreen && !toolbarVisible && (
              <div onMouseEnter={() => setToolbarVisible(true)} className="absolute inset-x-0 top-0 z-30 flex h-5 justify-center">
                <button
                  type="button"
                  onClick={() => setToolbarVisible(true)}
                  className="rounded-b-lg bg-canvas/85 px-3 py-0.5 text-[11px] text-ink shadow"
                >
                  显示控制栏
                </button>
              </div>
            )}

            {activeSession && activeSession.open_mode === 'embedded' && toolbarVisible && (
              <div
                onMouseEnter={() => {
                  if (toolbarHideTimerRef.current) window.clearTimeout(toolbarHideTimerRef.current)
                }}
                onMouseLeave={() => {
                  if (fullscreen) {
                    toolbarHideTimerRef.current = window.setTimeout(() => setToolbarVisible(false), 3000)
                  }
                }}
                className="absolute left-1/2 top-2.5 z-30 flex max-w-[96%] -translate-x-1/2 w-max flex-nowrap items-center gap-1 overflow-x-auto whitespace-nowrap rounded-xl [&>*]:shrink-0 border border-hairline bg-canvas/90 px-2.5 py-1.5 text-xs shadow-lg backdrop-blur"
              >
                <Pill tone={curStatus?.state === 'connected' ? 'ok' : 'warn'}>
                  {curStatus?.state === 'connected'
                    ? `已连接${latencyMs !== null ? ` · ${latencyMs}ms` : ''}`
                    : curStatus?.state === 'auth_needed'
                      ? '待输入密码'
                      : curStatus?.state === 'waiting_frame'
                        ? '等待画面'
                        : curStatus?.state === 'connecting'
                          ? '连接中'
                          : '已断开'}
                </Pill>
                {activeSession.protocol === 'vnc' && (curStatus?.state === 'connected' || curStatus?.state === 'waiting_frame') && (
                  <button
                    type="button"
                    onClick={() => canvasRef.current?.refreshFrame?.()}
                    className="ui-btn h-6 px-2 text-[11px]"
                    title="以兼容编码重新请求整屏，不断开会话"
                  >
                    刷新画面
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => updatePrefs({ ...effectivePrefs, scaleMode: effectivePrefs.scaleMode === 'fit' ? 'original' : 'fit' })}
                  className="ui-btn h-6 px-2 text-[11px]"
                >
                  {effectivePrefs.scaleMode === 'fit' ? '自适应' : '原始尺寸'}
                </button>
                <select
                  value={effectivePrefs.quality}
                  onChange={(e) => updatePrefs({ ...effectivePrefs, quality: e.target.value as DesktopPreferences['quality'] })}
                  className="ui-input-sm h-6 text-[11px]"
                >
                  <option value="smooth">流畅</option>
                  <option value="balanced">均衡</option>
                  <option value="hd">高清</option>
                </select>
                <button
                  type="button"
                  disabled={activeSession.read_only}
                  onClick={() => canvasRef.current?.sendKeyCombo([0xffe3, 0xffe9, 0xffff], true)}
                  className="ui-btn h-6 px-2 text-[11px] disabled:opacity-40"
                  title="发送 Ctrl+Alt+Del"
                >
                  Ctrl+Alt+Del
                </button>
                <button
                  type="button"
                  disabled={activeSession.read_only}
                  onClick={() => canvasRef.current?.sendKeyCombo([0xffe9, 0xff09])}
                  className="ui-btn h-6 px-2 text-[11px] disabled:opacity-40"
                  title="发送 Alt+Tab"
                >
                  Alt+Tab
                </button>
                <button
                  type="button"
                  disabled={activeSession.read_only}
                  onClick={() => canvasRef.current?.sendKeyCombo([0xffeb])}
                  className="ui-btn h-6 px-2 text-[11px] disabled:opacity-40"
                  title="发送 Win / Super 键"
                >
                  Win
                </button>
                <button
                  type="button"
                  disabled={activeSession.read_only}
                  onClick={() => setImeOpen(true)}
                  className="ui-btn h-6 px-2 text-[11px] disabled:opacity-40"
                  title="虚拟键盘 / 发送文本（适合手机或中文输入）"
                >
                  <Keyboard className="h-3 w-3" /> 输入
                </button>
                <button
                  type="button"
                  onClick={() => void toggleReadOnly(activeSession)}
                  className={`ui-btn h-6 px-2 text-[11px] ${activeSession.read_only ? 'ui-btn-primary' : ''}`}
                >
                  {activeSession.read_only ? <Eye className="h-3 w-3" /> : <EyeOff className="h-3 w-3" />}
                  {activeSession.read_only ? '只读中' : '只读'}
                </button>
                <button type="button" onClick={() => setClipboardOpen(true)} className="ui-btn h-6 px-2 text-[11px]" title="文本/图片剪贴板收发">
                  <Clipboard className="h-3 w-3" /> 剪贴板
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setDriveOpen(true)
                    setDriveError('')
                    if (activeSession.protocol === 'rdp') {
                      setDriveBusy(true)
                      raApi
                        .driveList(activeSession.id)
                        .then((r) => setDriveEntries(r.entries || []))
                        .catch((e: any) => {
                          setDriveEntries([])
                          setDriveError(e.message || '当前会话未启用 RDP 虚拟盘')
                        })
                        .finally(() => setDriveBusy(false))
                    } else {
                      setDriveEntries([])
                      setDriveError('VNC 协议本身不提供文件传输通道，请优先通过 SFTP 传输文件（需目标已启用 SSH/SFTP）')
                    }
                  }}
                  className="ui-btn h-6 px-2 text-[11px]"
                  title="文件传输 / RDP 隔离虚拟盘"
                >
                  <FolderOpen className="h-3 w-3" /> 文件
                </button>
                {fullscreen && (
                  <button
                    type="button"
                    onClick={() => setToolbarVisible(false)}
                    className="ui-btn h-6 px-2 text-[11px]"
                    title="收起悬浮控制栏（移至顶部或按 Ctrl+Shift+Alt+T 唤回）"
                  >
                    收起
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => updatePrefs({ ...effectivePrefs, touchMode: effectivePrefs.touchMode === 'direct' ? 'trackpad' : 'direct' })}
                  className="ui-btn h-6 px-2 text-[11px]"
                  title="切换直接触摸与触控板模式"
                >
                  {effectivePrefs.touchMode === 'direct' ? <Hand className="h-3 w-3" /> : <MousePointerClick className="h-3 w-3" />}
                  {effectivePrefs.touchMode === 'direct' ? '直接触摸' : '触控板'}
                </button>
                <button
                  type="button"
                  disabled={activeSession.read_only}
                  onClick={() => canvasRef.current?.sendMouseClick('left')}
                  className="ui-btn h-6 px-1.5 text-[11px] disabled:opacity-40 sm:hidden"
                  title="发送鼠标左键点击"
                >
                  左键
                </button>
                <button
                  type="button"
                  disabled={activeSession.read_only}
                  onClick={() => canvasRef.current?.sendMouseClick('right')}
                  className="ui-btn h-6 px-1.5 text-[11px] disabled:opacity-40"
                  title="发送鼠标右键点击（便于触屏或触控板）"
                >
                  右键
                </button>
                {activeSession.protocol === 'rdp' && (
                  <button
                    type="button"
                    onClick={() => updatePrefs({ ...effectivePrefs, soundEnabled: !effectivePrefs.soundEnabled })}
                    className="ui-icon-btn h-6 w-6"
                    title={effectivePrefs.soundEnabled ? '静音 RDP 音频' : '开启 RDP 音频输出'}
                  >
                    {effectivePrefs.soundEnabled ? <Volume2 className="h-3.5 w-3.5" /> : <VolumeX className="h-3.5 w-3.5" />}
                  </button>
                )}
                <button type="button" onClick={() => canvasRef.current?.screenshot()} className="ui-icon-btn h-6 w-6" title="保存本机 PNG 截图">
                  <Camera className="h-3.5 w-3.5" />
                </button>
                <button type="button" onClick={() => canvasRef.current?.reconnect()} className="ui-icon-btn h-6 w-6" title="重新连接">
                  <RefreshCw className="h-3.5 w-3.5" />
                </button>
                <button
                  type="button"
                  onClick={() => {
                    const next = !fullscreen
                    setFullscreen(next)
                    if (next) setToolbarVisible(false)
                  }}
                  className="ui-icon-btn h-6 w-6"
                  title={fullscreen ? '退出全屏' : '全屏（顶部悬停或 Ctrl+Shift+Alt+T 唤回控制栏）'}
                >
                  {fullscreen ? <Minimize className="h-3.5 w-3.5" /> : <Maximize className="h-3.5 w-3.5" />}
                </button>
                <button
                  type="button"
                  onClick={() => void closeSession(activeSession.id)}
                  className="ui-icon-btn h-6 w-6 hover:!text-tone-error"
                  title="断开桌面"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            )}

            {!activeSession ? (
              <div className="flex h-full items-center justify-center p-6 text-center">
                <EmptyState
                  icon={Monitor}
                  title="选择设备打开远程桌面"
                  description="Windows 推荐 RDP（内置 Guacamole 客户端与 guacd 网关，支持声音与原生客户端），macOS 屏幕共享与 Linux 推荐 VNC（内置 noVNC，支持 DES/ARD 认证、只读与截图）。"
                />
              </div>
            ) : activeSession.open_mode === 'native' ? (
              <div className="flex h-full items-center justify-center p-6">
                <div className="max-w-md space-y-3 rounded-xl border border-hairline bg-canvas p-5 text-sm">
                  <div className="font-semibold text-ink">
                    原生客户端会话 · {activeSession.device_name} ({activeSession.protocol.toUpperCase()})
                  </div>
                  <p className="text-xs text-muted">
                    已交给系统原生客户端（运行状态未知）。如存在受控本地转发，可随时在此或全局会话中心关闭。
                  </p>
                  {activeSession.local_forward_addr && (
                    <div className="rounded bg-surface p-2 font-mono text-xs text-ink">
                      本地回环转发：{activeSession.local_forward_addr}
                    </div>
                  )}
                  <div className="flex gap-2">
                    <button
                      type="button"
                      onClick={() => raApi.launchNative(activeSession.id).then(setNativeLaunch).catch((e: any) => notify(e.message, true))}
                      className="ui-btn ui-btn-primary text-xs"
                    >
                      查看启动信息 / 重新下载
                    </button>
                    <button type="button" onClick={() => void closeSession(activeSession.id)} className="ui-btn text-xs text-tone-error">
                      结束记录与转发
                    </button>
                  </div>
                </div>
              </div>
            ) : null}
            {/* 保留各桌面协议实例，只有前台会话独占工具栏、键盘与剪贴板。 */}
            {sessions.filter((item) => item.open_mode === 'embedded').map((desk) => {
              const selected = desk.id === activeSession?.id
              const profile = devices.find((d) => d.id === desk.device_id)?.profiles?.find((p) => p.id === desk.profile_id)
              const deskPrefs = selected ? effectivePrefs : mergeDesktopPrefs(prefs, profile?.preferences)
              return <div key={desk.id} className="absolute inset-0" style={{ visibility: selected ? 'visible' : 'hidden' }} inert={!selected || !active}>
              <Suspense
                fallback={
                  <div className="flex h-full items-center justify-center gap-2 text-xs text-muted">
                    <Loader2 className="h-4 w-4 animate-spin" /> 正在按需载入协议客户端...
                  </div>
                }
              >
                {desk.protocol === 'vnc' ? (
                  <VncCanvas
                    ref={selected ? canvasRef : null}
                    session={desk}
                    prefs={deskPrefs}
                    password={vncPasswords[desk.id]}
                    active={active && selected}
                    onStateChange={(st, msg) => {
                      setConnState((m) => ({ ...m, [desk.id]: { state: st, msg } }))
                      if (st === 'disconnected') {
                        // 下次握手重新询问，避免反复重发失败的口令。
                        setVncPasswords(({ [desk.id]: _old, ...others }) => others)
                        setPrompts(({ [desk.id]: _old, ...others }) => others)
                      }
                    }}
                    onClipboardReceived={handleRemoteClipboard}
                    onCredentialsRequired={(types) => {
                      setPrompts((prev) => ({ ...prev, [desk.id]: types }))
                    }}
                  />
                ) : (
                  <RdpCanvas
                    ref={selected ? canvasRef : null}
                    session={desk}
                    prefs={deskPrefs}
                    active={active && selected}
                    onStateChange={(st, msg) => setConnState((m) => ({ ...m, [desk.id]: { state: st, msg } }))}
                    onClipboardReceived={handleRemoteClipboard}
                    onClipboardImageReceived={(url) => {
                      setClipRecvImage(url)
                      notify('收到远端桌面图片剪贴板，可在剪贴板面板查看')
                    }}
                  />
                )}
              </Suspense>
              </div>
            })}

            {curStatus?.msg && curStatus.state !== 'connected' && (
              <div className="pointer-events-none absolute bottom-4 left-1/2 z-30 w-max max-w-[90%] -translate-x-1/2">
                <Notice tone="warn">{curStatus.msg}</Notice>
              </div>
            )}
          </div>
        </div>
      </div>

      <ConnectDialog
        open={active && Boolean(connectTarget)}
        device={connectTarget?.device || null}
        purpose="desktop"
        initialPrep={connectTarget?.initialPrep}
        onClose={() => setConnectTarget(null)}
        onConnected={handleConnected}
      />

      {/* VNC 实时凭据补输弹窗 */}
      <Dialog
        open={active && !!vncCredPrompt && activeId === activeSession?.id}
        title="输入 VNC 认证凭据"
        description="凭据仅用于当前 noVNC 握手，不会明文回传或写入日志。"
        onClose={dismissPrompt}
        footer={
          <>
            <button type="button" onClick={dismissPrompt} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button type="button" onClick={submitVncCreds} className="ui-btn ui-btn-primary">
              <KeyRound className="h-3.5 w-3.5" /> 提交认证
            </button>
          </>
        }
      >
        <div className="space-y-3 text-xs">
          {vncCredPrompt?.includes('username') && (
            <div>
              <label className="mb-1 block text-muted">用户名</label>
              <input value={vncCredUser} onChange={(e) => setVncCredUser(e.target.value)} className="ui-input w-full" />
            </div>
          )}
          <div>
            <label className="mb-1 block text-muted">VNC 密码</label>
            <input
              type="password"
              value={vncCredPass}
              onChange={(e) => setVncCredPass(e.target.value)}
              onKeyDown={(e) => e.key === 'Enter' && submitVncCreds()}
              className="ui-input w-full"
              autoFocus
            />
          </div>
        </div>
      </Dialog>

      {/* 移动端 / 中文 IME 文本输入桥接弹窗 */}
      <Dialog
        open={active && imeOpen}
        title="发送文本到远端桌面"
        description="适合移动端虚拟键盘或中文输入法；提交后将逐字符或经剪贴板发送。"
        onClose={() => setImeOpen(false)}
        footer={
          <>
            <button type="button" onClick={() => setImeOpen(false)} className="ui-btn ui-btn-ghost">
              取消
            </button>
            <button
              type="button"
              onClick={() => {
                canvasRef.current?.sendClipboard(imeText)
                notify('已写入远端剪贴板，可在远端按 Ctrl+V / Cmd+V 粘贴')
                setImeOpen(false)
                setImeText('')
              }}
              className="ui-btn"
            >
              经剪贴板发送
            </button>
            <button
              type="button"
              onClick={() => {
                canvasRef.current?.sendText(imeText)
                setImeOpen(false)
                setImeText('')
              }}
              className="ui-btn ui-btn-primary"
            >
              直接键入
            </button>
          </>
        }
      >
        <textarea
          rows={3}
          value={imeText}
          onChange={(e) => setImeText(e.target.value)}
          placeholder="输入英文、命令或中文文本..."
          className="ui-input w-full text-sm"
          autoFocus
        />
      </Dialog>

      {/* 原生客户端启动描述弹窗 */}
      <Dialog
        open={active && Boolean(nativeLaunch)}
        title={`原生 ${nativeLaunch?.protocol?.toUpperCase() || ''} 客户端启动`}
        description="生成的启动文件与 URI 绝不包含密码，密码需在系统原生客户端内输入。"
        onClose={() => setNativeLaunch(null)}
      >
        {nativeLaunch && (
          <div className="space-y-3 text-xs">
            <Notice tone={nativeLaunch.available ? 'info' : 'warn'}>{nativeLaunch.status_note}</Notice>
            {nativeLaunch.available && (
              <div className="flex flex-wrap gap-2">
                {nativeLaunch.download_content && (
                  <button type="button" onClick={() => downloadRdpFile(nativeLaunch)} className="ui-btn ui-btn-primary">
                    <Download className="h-3.5 w-3.5" /> 下载 {nativeLaunch.download_file_name}
                  </button>
                )}
                {nativeLaunch.launch_uri && (
                  <a href={nativeLaunch.launch_uri} className="ui-btn">
                    <ExternalLink className="h-3.5 w-3.5" /> 唤起系统客户端
                  </a>
                )}
              </div>
            )}
          </div>
        )}
      </Dialog>

      {/* 双向文本与图片剪贴板弹窗 */}
      <Dialog open={active && clipboardOpen} title="远程桌面剪贴板" onClose={() => setClipboardOpen(false)}>
        <div className="space-y-3 text-xs">
          <div>
            <label className="mb-1 block text-muted">发送文本到远端桌面</label>
            <textarea rows={3} value={clipSendText} onChange={(e) => setClipSendText(e.target.value)} className="ui-input w-full font-mono" />
            <div className="mt-1.5 flex flex-wrap items-center gap-2">
              <button
                type="button"
                onClick={() => {
                  canvasRef.current?.sendClipboard(clipSendText)
                  notify('已发送到远端剪贴板')
                }}
                className="ui-btn ui-btn-primary"
              >
                发送文本
              </button>
              {activeSession?.protocol === 'rdp' && (
                <label className="ui-btn cursor-pointer">
                  <Upload className="h-3.5 w-3.5" /> 发送图片到剪贴板
                  <input
                    type="file"
                    accept="image/png,image/jpeg,image/webp"
                    className="hidden"
                    onChange={(e) => {
                      const f = e.target.files?.[0]
                      if (f) {
                        canvasRef.current?.sendClipboardImage?.(f)
                        notify(`已发送图片 ${f.name} 到远端剪贴板`)
                      }
                      e.target.value = ''
                    }}
                  />
                </label>
              )}
            </div>
          </div>
          <div>
            <label className="mb-1 block text-muted">从远端收到的文本</label>
            <textarea rows={3} readOnly value={clipRecvText} className="ui-input w-full font-mono bg-surface" />
          </div>
          {clipRecvImage && (
            <div>
              <label className="mb-1 block text-muted">从远端收到的图片</label>
              <img src={clipRecvImage} alt="远端剪贴板图片" className="max-h-48 rounded border border-hairline-soft object-contain" />
            </div>
          )}
        </div>
      </Dialog>

      {/* 文件传输 / RDP 会话隔离虚拟盘弹窗 */}
      <Dialog
        open={active && driveOpen}
        title={activeSession?.protocol === 'rdp' ? 'RDP 隔离虚拟盘（DashbordDrive）与 SFTP' : '远程桌面文件传输'}
        description="优先使用 SFTP 传输文件；RDP 开启虚拟盘时，上传的文件会出现在远端此电脑的 DashbordDrive 共享盘中，会话结束自动清理。"
        onClose={() => setDriveOpen(false)}
      >
        <div className="space-y-3 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-surface p-2.5">
            <span className="text-muted">需要完整目录浏览或大文件传输？</span>
            {activeSession && (
              <button
                type="button"
                onClick={() => {
                  setDriveOpen(false)
                  openWorkspace({ deviceId: activeSession.device_id, purpose: 'files' })
                }}
                className="ui-btn ui-btn-primary h-7 text-xs"
              >
                <FolderOpen className="h-3.5 w-3.5" /> 打开该设备 SFTP 文件面板
              </button>
            )}
          </div>
          {driveError ? (
            <Notice tone="info">{driveError}</Notice>
          ) : (
            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <span className="font-medium text-ink">DashbordDrive 虚拟盘文件</span>
                <div className="flex items-center gap-1.5">
                  <label className="ui-btn ui-btn-primary h-7 cursor-pointer text-xs">
                    <Upload className="h-3.5 w-3.5" /> 上传到虚拟盘
                    <input
                      type="file"
                      multiple
                      className="hidden"
                      onChange={async (e) => {
                        const files = e.target.files
                        if (!files || !files.length || !activeSession) return
                        const fd = new FormData()
                        Array.from(files).forEach((f) => fd.append('files', f, f.name))
                        setDriveBusy(true)
                        try {
                          const resp = await fetch(`${RA_BASE}/sessions/${activeSession.id}/drive/upload`, {
                            method: 'POST',
                            body: fd,
                            credentials: 'include',
                          })
                          if (!resp.ok) throw new Error(await resp.text())
                          notify('已上传到 RDP 隔离虚拟盘')
                          const r = await raApi.driveList(activeSession.id)
                          setDriveEntries(r.entries || [])
                        } catch (err: any) {
                          notify(err.message || '虚拟盘上传失败', true)
                        } finally {
                          setDriveBusy(false)
                          e.target.value = ''
                        }
                      }}
                    />
                  </label>
                  <button
                    type="button"
                    onClick={() => {
                      if (!activeSession) return
                      setDriveBusy(true)
                      raApi
                        .driveList(activeSession.id)
                        .then((r) => setDriveEntries(r.entries || []))
                        .catch(() => {})
                        .finally(() => setDriveBusy(false))
                    }}
                    className="ui-icon-btn h-7 w-7"
                  >
                    <RefreshCw className={`h-3.5 w-3.5 ${driveBusy ? 'animate-spin' : ''}`} />
                  </button>
                </div>
              </div>
              {driveEntries.length === 0 ? (
                <div className="rounded border border-dashed border-hairline p-4 text-center text-muted">虚拟盘当前为空</div>
              ) : (
                <div className="max-h-56 divide-y divide-hairline-soft overflow-y-auto rounded border border-hairline-soft">
                  {driveEntries.map((item) => (
                    <div key={item.name} className="flex items-center justify-between px-2.5 py-1.5">
                      <div className="min-w-0 truncate font-mono text-ink">
                        {item.name} <span className="text-[11px] text-muted">({formatBytes(item.size)})</span>
                      </div>
                      <div className="flex shrink-0 items-center gap-1">
                        {activeSession && (
                          <a
                            href={`${RA_BASE}/sessions/${activeSession.id}/drive/download?name=${encodeURIComponent(item.name)}`}
                            className="ui-icon-btn h-6 w-6"
                            title="下载"
                          >
                            <Download className="h-3.5 w-3.5" />
                          </a>
                        )}
                        <button
                          type="button"
                          onClick={async () => {
                            if (!activeSession) return
                            await raApi.driveDelete(activeSession.id, item.name)
                            const r = await raApi.driveList(activeSession.id)
                            setDriveEntries(r.entries || [])
                          }}
                          className="ui-icon-btn h-6 w-6 text-tone-error"
                          title="删除"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      </Dialog>

      {/* 桌面偏好弹窗 */}
      <Dialog open={active && prefsOpen} title="远程桌面偏好" onClose={() => setPrefsOpen(false)}>
        <div className="space-y-3 text-xs">
          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="mb-1 block text-muted">首选协议</label>
              <select
                value={prefs.defaultProtocol || 'auto'}
                onChange={(e) => updatePrefs({ ...prefs, defaultProtocol: e.target.value as DesktopPreferences['defaultProtocol'] })}
                className="ui-input w-full"
              >
                <option value="auto">按目标系统自动推荐</option>
                <option value="rdp">优先 RDP</option>
                <option value="vnc">优先 VNC</option>
              </select>
            </div>
            <div>
              <label className="mb-1 block text-muted">分辨率偏好</label>
              <select
                value={prefs.resolution || 'auto'}
                onChange={(e) => updatePrefs({ ...prefs, resolution: e.target.value as DesktopPreferences['resolution'] })}
                className="ui-input w-full"
              >
                <option value="auto">自适应窗口</option>
                <option value="1280x800">1280 × 800</option>
                <option value="1920x1080">1920 × 1080</option>
                <option value="2560x1440">2560 × 1440</option>
              </select>
            </div>
            <div>
              <label className="mb-1 block text-muted">缩放模式</label>
              <select
                value={prefs.scaleMode}
                onChange={(e) => updatePrefs({ ...prefs, scaleMode: e.target.value as DesktopPreferences['scaleMode'] })}
                className="ui-input w-full"
              >
                <option value="fit">自适应窗口</option>
                <option value="original">1:1 原始像素</option>
              </select>
            </div>
            <div>
              <label className="mb-1 block text-muted">移动端触摸模式</label>
              <select
                value={prefs.touchMode}
                onChange={(e) => updatePrefs({ ...prefs, touchMode: e.target.value as DesktopPreferences['touchMode'] })}
                className="ui-input w-full"
              >
                <option value="direct">直接触摸</option>
                <option value="trackpad">触控板模式</option>
              </select>
            </div>
          </div>
          <div>
            <label className="mb-1 block text-muted">默认打开方式</label>
            <Segmented<'embedded' | 'native'>
              value={prefs.defaultOpenMode}
              onChange={(v) => updatePrefs({ ...prefs, defaultOpenMode: v })}
              options={[
                { value: 'embedded', label: '浏览器内嵌' },
                { value: 'native', label: '系统原生' },
              ]}
            />
          </div>
          <div>
            <label className="mb-1 block text-muted">默认画质</label>
            <Segmented<'smooth' | 'balanced' | 'hd'>
              value={prefs.quality}
              onChange={(v) => updatePrefs({ ...prefs, quality: v })}
              options={[
                { value: 'smooth', label: '流畅' },
                { value: 'balanced', label: '均衡' },
                { value: 'hd', label: '高清' },
              ]}
            />
          </div>
          <div className="space-y-1">
            <label className="flex cursor-pointer items-center gap-2">
              <input
                type="checkbox"
                checked={prefs.soundEnabled}
                onChange={(e) => updatePrefs({ ...prefs, soundEnabled: e.target.checked })}
              />
              <span>开启 RDP 声音输出</span>
            </label>
            <label className="flex cursor-pointer items-center gap-2">
              <input
                type="checkbox"
                checked={Boolean(prefs.defaultFullscreen)}
                onChange={(e) => updatePrefs({ ...prefs, defaultFullscreen: e.target.checked })}
              />
              <span>打开内嵌桌面后默认进入全屏模式</span>
            </label>
          </div>
          <div>
            <label className="mb-1 block text-muted">剪贴板同步方式</label>
            <Segmented<'manual' | 'auto'>
              value={prefs.clipboardMode}
              onChange={(v) => updatePrefs({ ...prefs, clipboardMode: v })}
              options={[
                { value: 'manual', label: '手动收发（推荐）' },
                { value: 'auto', label: '自动同步（需本机策略授权）' },
              ]}
            />
            {prefs.clipboardMode === 'auto' && !allowAutoClipboard && (
              <div className="mt-1 text-[11px] text-tone-warn">当前本机策略未开启「允许自动双向同步剪贴板」，仍将保持手动模式。</div>
            )}
          </div>
        </div>
      </Dialog>
    </div>
  )
}
