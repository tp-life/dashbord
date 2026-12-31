/** 部署控制器通过宿主事件刷新机器与实例。项目配置只由授权能力提供，不缓存到本地存储。 */
import { elapsedReading, startReading } from './operationEvidence'
import { inspectionViews } from './inspection'
import { listProjectConfigs } from './projectConfig'
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Box, Cloud, Globe, KeyRound, Layers, LayoutDashboard, Loader2, RefreshCw, ScrollText, Server, Terminal, Wrench, Zap } from 'lucide-react'
import { api } from './runtime'
import type { NavItem } from './runtime'
import { useRegisterCommands, useSettingsChanged, useShell, type CommandItem } from './runtime'
import { useHostInfo } from './runtime'
import { deployHostEvent, deployProjectEvent, openRefEvent, openTaskEvent, openLink, useLiveEvent, type DeployHostRequest, type LiveTask, type UiLink } from './runtime'
import { isLocalHost, LOCAL_HOST_ID, type CloudflareConfig, type Deployment, type DeployTask, type Host, type InitTask, type OverviewData, type Project } from './runtime'
import { copyText } from './runtime'
import type { ProjectActions } from './projectPorts'
import { getDeployContext } from './setup'
import type { FrpInstallMode } from './components/FrpInstallModal'
import type { ProjectBasics, ProjectDeployPanelExtras } from './components/ProjectDeployPanel'
import { startPolling } from './runtime'
import { LazyMount } from './runtime'

// Code-split: each page loads when its tab is opened, each dialog when it is first opened.
const CaddyModal = lazy(() => import('./components/CaddyModal').then((m) => ({ default: m.CaddyModal })))
const CloudflarePage = lazy(() => import('./pages/CloudflarePage').then((m) => ({ default: m.CloudflarePage })))
const DeploymentsPage = lazy(() => import('./pages/DeploymentsPage').then((m) => ({ default: m.DeploymentsPage })))
const HostsPage = lazy(() => import('./pages/HostsPage').then((m) => ({ default: m.HostsPage })))
const InitScriptsPage = lazy(() => import('./pages/InitScriptsPage').then((m) => ({ default: m.InitScriptsPage })))
const OverviewPage = lazy(() => import('./pages/OverviewPage').then((m) => ({ default: m.OverviewPage })))
const ProjectDeployPanel = lazy(() => import('./components/ProjectDeployPanel').then((m) => ({ default: m.ProjectDeployPanel })))
const BatchDeployModal = lazy(() => import('./components/BatchDeployModal').then((m) => ({ default: m.BatchDeployModal })))
const DeployModal = lazy(() => import('./components/DeployModal').then((m) => ({ default: m.DeployModal })))
const EnvQuickModal = lazy(() => import('./components/EnvQuickModal').then((m) => ({ default: m.EnvQuickModal })))
const HeadscaleModal = lazy(() => import('./components/HeadscaleModal').then((m) => ({ default: m.HeadscaleModal })))
const DashbordServerModal = lazy(() => import('./components/DashbordServerModal').then((m) => ({ default: m.DashbordServerModal })))
const ProxyNodeModal = lazy(() => import('./components/ProxyNodeModal').then((m) => ({ default: m.ProxyNodeModal })))
const TailnetJoinModal = lazy(() => import('./components/TailnetJoinModal').then((m) => ({ default: m.TailnetJoinModal })))
const HostInitModal = lazy(() => import('./components/HostInitModal').then((m) => ({ default: m.HostInitModal })))
const LogDrawer = lazy(() => import('./components/LogDrawer').then((m) => ({ default: m.LogDrawer })))
const QuickDeployModal = lazy(() => import('./components/QuickDeployModal').then((m) => ({ default: m.QuickDeployModal })))
const FrpInstallModal = lazy(() => import('./components/FrpInstallModal').then((m) => ({ default: m.FrpInstallModal })))

export type DeployTab = 'overview' | 'hosts' | 'deployments' | 'init' | 'cloudflare'

export interface DeployController {
  /** Sidebar entries of the deploy pages (sections 运行 / 机器). */
  navItems: NavItem<DeployTab>[]
  /** Renders one deploy page. */
  page: (tab: DeployTab) => ReactNode
  /** Dialogs and drawers (deploy console, logs, env, Caddy, installers). */
  overlays: ReactNode
  /** Extra info for the sidebar footer. */
  footerExtra: ReactNode
  openQuickDeploy: () => void
  /** Content of a project's 部署 tab (configuration, instances, artifacts). */
  renderProjectDeploy: (p: ProjectBasics, onProjectChanged: () => void, focusRef?: string, focusSeq?: number, extras?: ProjectDeployPanelExtras) => ReactNode
  /** 标明最新一次部署概览是否成功，失联时不把缺少计数解释成零实例。 */
  instanceStatsReady: boolean
  /** 按项目汇总总数、运行数与停止或失败数。 */
  instanceStats: Map<string, { total: number; running: number; bad: number; stopped: number; unknown: number }>
  /** Reloads deploy data (after a project changed elsewhere). */
  refresh: () => void
}

/**
 * 接收部署页签导航和按标识打开项目的回调，返回维护实例、巡检、弹窗和实时状态的控制器。
 * 所有导航通过宿主传入的端口发起，外部能力不可用时保留本地操作或提示用户。
 */
export function useDeployController(
  navigate: (tab: DeployTab) => void,
  /** Opens a project's detail; ref "deploy" or "deploy:<deploymentId>" selects its 部署 tab. */
  openProject: (projectId: string, ref: string) => void,
): DeployController {
  const shell = useShell()
  const hostInfo = useHostInfo()
  const { notify, confirm } = shell
  // ShellChrome recreates refreshAuth/openTerminal whenever the active module changes; keep refs so
  // switching modules does not re-trigger initial data fetches or re-register every ⌘K command.
  const refreshAuthRef = useRef(shell.refreshAuth)
  refreshAuthRef.current = shell.refreshAuth
  const openTerminalRef = useRef(shell.openTerminal)
  openTerminalRef.current = shell.openTerminal
  const navRef = useRef(navigate)
  navRef.current = navigate
  const setTab = useCallback((t: DeployTab) => navRef.current(t), [])
  const openProjRef = useRef(openProject)
  openProjRef.current = openProject
  const showProject = useCallback((id: string, deploymentId?: string) => openProjRef.current(id, deploymentId ? `deploy:${deploymentId}` : 'deploy'), [])

  // Core data
  const [overview, setOverview] = useState<OverviewData | null>(null)
  // 以服务器返回的时刻为基准。时钟偏差不会让跨设备查看的旧结果重新有效。
  const [reading, setReading] = useState<ReturnType<typeof startReading> | null>(null)
  const [expiry, setExpiry] = useState(0)
  const [instanceStatsReady, setInstanceStatsReady] = useState(false)
  const [projects, setProjects] = useState<Project[]>([])
  const [initTasks, setInitTasks] = useState<InitTask[]>([])
  const [deployTasks, setDeployTasks] = useState<DeployTask[]>([])
  const [cfConfig, setCFConfig] = useState<CloudflareConfig | null>(null)
  const prevRunningInitRef = useRef<Set<string>>(new Set())
  const prevRunningDeployRef = useRef<Set<string>>(new Set())

  // Modules / drawers
  const [quickDeployOpen, setQuickDeployOpen] = useState(false)
  // Cross-page jump target: the page scrolls to / highlights the item (seq re-triggers the same id).
  const [focus, setFocus] = useState<{
    tab: DeployTab
    id: string
    seq: number
  } | null>(null)
  const [initHost, setInitHost] = useState<Host | null>(null)
  const [headscaleHost, setHeadscaleHost] = useState<Host | null>(null)
  const [dashbordServerHost, setDashbordServerHost] = useState<Host | null>(null)
  const [proxyNodeHost, setProxyNodeHost] = useState<Host | null>(null)
  const [tailnetHost, setTailnetHost] = useState<Host | null>(null)
  const [frpTarget, setFrpTarget] = useState<{
    mode: FrpInstallMode
    hostId: string
    from?: UiLink
  } | null>(null)
  const [hostRequest, setHostRequest] = useState<(DeployHostRequest & { seq: number }) | null>(null)
  // 部署实例 filtered to one machine (from 机器 / 概览).
  const [hostFilter, setHostFilter] = useState<{ hostId: string; seq: number } | null>(null)
  const openHost = useCallback(
    (hostId: string) => {
      if (isLocalHost(hostId)) {
        openLink({ module: 'local' })
        return
      }
      setTab('hosts')
      setHostRequest((r) => ({ kind: 'show', query: '', hostId, seq: (r?.seq || 0) + 1 }))
    },
    [setTab],
  )
  const openHostInstances = useCallback(
    (h: Host) => {
      setTab('deployments')
      setHostFilter((f) => ({ hostId: h.id, seq: (f?.seq || 0) + 1 }))
    },
    [setTab],
  )
  useEffect(() => {
    const on = (e: Event) => {
      const req = (e as CustomEvent<DeployHostRequest>).detail
      setTab('hosts')
      if (req.kind === 'frp') {
        setFrpTarget({ mode: req.mode, hostId: req.hostId, from: req.from })
        return
      }
      setHostRequest((r) => ({ ...req, seq: (r?.seq || 0) + 1 }))
    }
    window.addEventListener(deployHostEvent(), on)
    return () => window.removeEventListener(deployHostEvent(), on)
  }, [setTab])
  const [deployTarget, setDeployTarget] = useState<{
    dep: Deployment
    autoStart: boolean
  } | null>(null)
  const [batchDeployTarget, setBatchDeployTarget] = useState<{
    project: Project
    instances: Deployment[]
    autoStart?: boolean
  } | null>(null)
  const [envTarget, setEnvTarget] = useState<{ kind: 'project'; project: Project } | { kind: 'deployment'; deployment: Deployment; project?: Project } | null>(
    null,
  )
  const [logTarget, setLogTarget] = useState<Deployment | null>(null)
  const [caddyTarget, setCaddyTarget] = useState<Deployment | null>(null)

  const refreshCloudflare = useCallback(async () => {
    try {
      setCFConfig(await api<CloudflareConfig>('/api/cloudflare/config'))
    } catch {
      // ignore
    }
  }, [])

  const refreshVersion = useRef(0)
  /** 无参数，返回 Promise<void>。并行读取概览与项目配置，过期结果直接丢弃，最新请求失败时通知用户。 */
  const refreshAll = useCallback(async () => {
    const version = ++refreshVersion.current
    if (!navigator.onLine) {
      setReading(null)
      setInstanceStatsReady(false)
      return
    }
    try {
      // 主机和部署流水独立于项目配置。提供方不可用时清空旧的配置快照，禁止继续编辑失效的引用。
      // 读取前就开始计时。概览传输、项目配置超时和标签页休眠都应从现场证据的有效期中扣除。
      const started = startReading()
      const snapshot = api<OverviewData>('/api/overview', { cache: 'no-store' })
      const [ov, configs] = await Promise.allSettled([snapshot, listProjectConfigs()])
      // 跨设备合入可能与本机操作重叠。旧请求即使最后返回，也不能恢复已撤销的配置或覆盖更新的实例。
      if (version !== refreshVersion.current) return
      setProjects(configs.status === 'fulfilled' ? configs.value : [])
      // 只有最新完整结果能对外声明统计就绪。配置加载独立失败不影响实例计数。
      setInstanceStatsReady(ov.status === 'fulfilled' && Array.isArray(ov.value.deployments) && !!ov.value.signals)
      if (ov.status === 'rejected') {
        // 整个概览请求失败才撤销主机和实例的全部证据。仅回执统计失败时仍可展示本轮主机读数。
        setReading(null)
        throw ov.reason
      }
      setReading(started)
      setOverview(ov.value)
      if (configs.status === 'rejected') throw configs.reason
    } catch (e: any) {
      if (String(e.message).includes('口令')) {
        refreshAuthRef.current()
        return
      }
      notify('加载数据失败: ' + e.message, true)
    }
  }, [notify])

  /** 无参数，返回移除网络监听的清理函数。断网时保留列表供阅读，但撤销运行结论和所有在途概览。
   * 重连后只读取已保存的证据，不自动探活、发版或续签恢复许可。 */
  useEffect(() => {
    /** 无参数及返回值，推进请求序号，令断网前发出的慢响应失效。 */
    const offline = () => {
      refreshVersion.current++
      setReading(null)
      setInstanceStatsReady(false)
    }
    /** 无参数及返回值，读取失败沿用公开提示。 */
    const online = () => { void refreshAll() }
    window.addEventListener('offline', offline)
    window.addEventListener('online', online)
    return () => {
      window.removeEventListener('offline', offline)
      window.removeEventListener('online', online)
    }
  }, [refreshAll])

  const refreshInitTasks = useCallback(async () => {
    try {
      const list = await api<InitTask[]>('/api/init-tasks')
      setInitTasks(list)
      const prevRunning = prevRunningInitRef.current
      let anyJustCompleted = false
      for (const t of list) {
        if (prevRunning.has(t.id) && t.status !== 'running') {
          anyJustCompleted = true
          if (t.status === 'success') notify(`后台初始化已完成：${t.host_name}`)
          else if (t.status === 'error') notify(`后台初始化出错：${t.host_name} (${t.error || '请查看日志'})`, true)
        }
      }
      prevRunningInitRef.current = new Set(list.filter((t) => t.status === 'running').map((t) => t.id))
      if (anyJustCompleted) refreshAll()
    } catch {
      // ignore
    }
  }, [notify, refreshAll])

  /** 无参数，返回 Promise<void>。按任务号识别本次观察到的结束事件，查询失败保留原有现场，避免误报。
   * 未核实可能已有远端修改，只提示用户核对，不自动重新提交。 */
  const refreshDeployTasks = useCallback(async () => {
    try {
      const list = await api<DeployTask[]>('/api/deploy-tasks')
      setDeployTasks(list)
      const prevRunning = prevRunningDeployRef.current
      let anyJustCompleted = false
      for (const t of list) {
        if (prevRunning.has(t.id) && t.status !== 'running') {
          anyJustCompleted = true
          if (t.status === 'success') notify(`发布完成：${t.title}`)
          else if (t.status === 'unverified') notify('发布结果待核实，请用原任务号核对回执 · ' + t.id, true)
          else if (t.status === 'error') notify(`发布失败：${t.title} (${t.error || '请查看日志'})`, true)
        }
      }
      prevRunningDeployRef.current = new Set(list.filter((t) => t.status === 'running').map((t) => t.id))
      if (anyJustCompleted) refreshAll()
    } catch {
      // ignore
    }
  }, [notify, refreshAll])

  useEffect(() => {
    refreshAll()
    refreshInitTasks()
    refreshDeployTasks()
    refreshCloudflare()
  }, [refreshAll, refreshInitTasks, refreshDeployTasks, refreshCloudflare])

  const runningInitCount = initTasks.filter((t) => t.status === 'running').length
  const runningDeployCount = deployTasks.filter((t) => t.status === 'running').length

  useEffect(() => {
    if (runningInitCount === 0 && runningDeployCount === 0) return
    return startPolling(
      () =>
        Promise.all([
          runningInitCount > 0 ? refreshInitTasks() : null,
          runningDeployCount > 0 ? refreshDeployTasks() : null,
        ]),
      2500,
      { immediate: false },
    )
  }, [runningInitCount, runningDeployCount, refreshInitTasks, refreshDeployTasks])

  const openDeploy = useCallback((dep: Deployment, autoStart = false) => {
    setDeployTarget({ dep, autoStart })
  }, [])

  // The task tray / home page ask to reopen a task's own view (see openTask in shell/live).
  const openTaskRef = useRef<(t: LiveTask) => void>(() => {})
  openTaskRef.current = (t: LiveTask) => {
    if (t.module !== 'deploy') return
    if (t.kind === 'init') {
      setTab('init')
      return
    }
    // Build tasks: the link itself opens the project's 部署 tab (OPEN_REF_EVENT).
    if (t.kind === 'build') return
    const task = deployTasks.find((x) => x.id === t.id)
    if (task) reopenRunningDeployTask(task)
    else refreshDeployTasks()
  }
  useEffect(() => {
    const onOpen = (e: Event) => openTaskRef.current((e as CustomEvent<LiveTask>).detail)
    window.addEventListener(openTaskEvent(), onOpen)
    return () => window.removeEventListener(openTaskEvent(), onOpen)
  }, [])
  useSettingsChanged('cloudflare', refreshCloudflare)
  useSettingsChanged('ssh-keys', refreshAll)

  const pendingRefresh = useRef<ReturnType<typeof setTimeout> | null>(null)
  /** 无参数，返回卸载清理函数。取消尚未发出的请求并作废在途结果，无错误。 */
  useEffect(() => {
    /** 无参数、无返回值。卸载后通知可能仍在传递，避免将旧请求写入后续挂载。 */
    return () => {
      if (pendingRefresh.current !== null) clearTimeout(pendingRefresh.current)
      pendingRefresh.current = null
      refreshVersion.current++
    }
  }, [])

  /** 接收宿主实时消息 m，按类型调度刷新，无返回值。请求异常由各自的读取入口处理。 */
  useLiveEvent((m) => {
    if (m.type === 'deploy.inspected' || m.type === 'deploy.configuration.changed' || m.type === 'deploy.environments.changed' || m.type === 'hosts.changed' || m.type === 'projects.changed' || m.type === 'reset') {
      // 实例仍经项目通道同步。短时间内两个通道可能一起到达，按首条消息计时，连续消息不能无限推迟刷新。
      if (pendingRefresh.current === null) {
        /** 无参数、无返回值。先释放计时标记，以便请求期间的新合入能再次调度。 */
        pendingRefresh.current = setTimeout(() => {
          pendingRefresh.current = null
          void refreshAll()
        }, 200)
      }
      if (m.type === 'reset') void refreshCloudflare()
      return
    }
    if (m.type === 'preferences.changed') {
      refreshCloudflare()
      return
    }
    if (!m.task || m.task.module !== 'deploy') return
    if (m.type === 'task.started' || m.type === 'task.finished') {
      if (m.task.kind === 'init') refreshInitTasks()
      if (m.task.kind === 'deploy') refreshDeployTasks()
    }
  })

  const reopenRunningDeployTask = (task: DeployTask) => {
    const allDeps = overview?.deployments || []
    if (task.kind === 'batch') {
      const proj = projects.find((p) => p.id === task.project_id)
      if (proj) {
        setBatchDeployTarget({
          project: proj,
          instances: allDeps.filter((d) => d.project_id === proj.id),
          autoStart: false,
        })
      }
    } else if (task.deployment_id) {
      const dep = allDeps.find((d) => d.id === task.deployment_id)
      if (dep) setDeployTarget({ dep, autoStart: false })
    }
  }

  /** 无参数，返回 Promise<void>。巡检失败仅报告错误，禁止用完成通知掩盖旧的运行状态。 */
  const inspectAll = useCallback(async () => {
    notify('正在执行全量巡检...')
    try {
      await api('/api/inspect-all', { method: 'POST' })
      notify('全量巡检已完成')
    } catch {
      notify('全量巡检未完成，请核对主机与实例状态', true)
    } finally {
      void refreshAll()
    }
  }, [notify, refreshAll])

  const jumpTo = useCallback(
    (t: DeployTab, id: string) => {
      setTab(t)
      setFocus((f) => ({ tab: t, id, seq: (f?.seq || 0) + 1 }))
    },
    [setTab],
  )
  useEffect(() => {
    const on = (e: Event) => {
      const req = (
        e as CustomEvent<{
          projectId: string
          tab?: 'projects' | 'deployments'
          deploymentId?: string
        }>
      ).detail
      refreshAll()
      showProject(req.projectId, req.tab === 'deployments' ? req.deploymentId : undefined)
    }
    window.addEventListener(deployProjectEvent(), on)
    return () => window.removeEventListener(deployProjectEvent(), on)
  }, [jumpTo, refreshAll])
  // SSH into a deployment's host, starting in its remote directory (or open local terminal / local service for __local__).
  const openDeployTerminal = useCallback(
    (d: Deployment) => {
      if (isLocalHost(d.host_id)) {
        // 只向项目能力发送目标目录和项目 ID，不读取对方的终端配置。
        type Open = ProjectActions['projects.open_local.v1']
        const ctx = getDeployContext()
        const opened: Promise<Open['res']> =
          d.project_id && ctx
            ? ctx.capabilities.call<Open['req'], Open['res']>('projects.open_local.v1', { project_id: d.project_id, kind: 'terminal', path: d.remote_dir })
            : Promise.resolve({ opened: false })
        opened
          .then((res) => {
            if (res.opened) {
              notify(`已用 ${res.opener_name || '终端'} 打开本机部署目录`)
              return
            }
            if (d.local_service_id) {
              openLink({ module: 'local', tab: 'services', ref: d.local_service_id })
              return
            }
            return copyText(`cd ${d.remote_dir}`).then((ok) => {
              notify(ok ? `已复制命令：cd ${d.remote_dir}` : `本机部署目录：${d.remote_dir}`)
            })
          })
          .catch(() => {
            if (d.local_service_id) openLink({ module: 'local', tab: 'services', ref: d.local_service_id })
          })
        return
      }
      const h = overview?.hosts?.find((x) => x.id === d.host_id)
      if (!h) {
        notify('未找到该实例所在的机器', true)
        return
      }
      openTerminalRef.current(h, {
        cwd: d.remote_dir || undefined,
        label: `${d.project_name || ''}${d.instance_name ? ` · ${d.instance_name}` : ''}`,
      })
    },
    [notify, overview?.hosts],
  )

  // ---------- ⌘K commands ----------
  const hosts = overview?.hosts
  const deployments = overview?.deployments
  const commands = useMemo<CommandItem[]>(() => {
    const projMap = new Map(projects.map((p) => [p.id, p]))
    const go = (t: DeployTab) => () => setTab(t)
    const all: CommandItem[] = [
      {
        id: 'act-quick-deploy',
        module: 'projects',
        category: '快捷操作',
        title: '一键快速部署新服务',
        sub: '自动识别目录 / Docker 并绑定本机或远程机器发布',
        icon: Zap,
        run: () => setQuickDeployOpen(true),
      },
      {
        id: 'act-inspect',
        module: 'projects',
        category: '快捷操作',
        title: '全量巡检全部机器与服务状态',
        sub: '立即探测 SSH、资源占用与容器/systemd/本机进程存活',
        icon: RefreshCw,
        run: inspectAll,
      },
      {
        id: 'nav-overview',
        module: 'projects',
        category: '页面跳转',
        title: '前往：部署概览（巡检与恢复）',
        icon: LayoutDashboard,
        run: go('overview'),
      },
      {
        id: 'nav-hosts',
        module: 'projects',
        category: '页面跳转',
        title: '前往：机器',
        icon: Server,
        run: go('hosts'),
      },
      {
        id: 'nav-deployments',
        module: 'projects',
        category: '页面跳转',
        title: '前往：部署实例',
        icon: LayoutDashboard,
        run: go('deployments'),
      },
      {
        id: 'nav-init',
        module: 'projects',
        category: '页面跳转',
        title: '前往：初始化脚本',
        icon: LayoutDashboard,
        run: go('init'),
      },
      {
        id: 'nav-cf',
        module: 'projects',
        category: '页面跳转',
        title: '前往：Cloudflare DNS',
        icon: Globe,
        run: go('cloudflare'),
      },
    ]
    for (const h of hosts || []) {
      all.push({
        id: `ssh-${h.id}`,
        module: 'deploy',
        category: 'Web SSH 终端',
        title: `打开终端 · ${h.name}`,
        sub: `${h.username}@${h.host}:${h.port}${h.jump_host_name ? ` (跳板: ${h.jump_host_name})` : ''}`,
        icon: Terminal,
        run: () => openTerminalRef.current(h),
      })
    }
    for (const d of deployments || []) {
      const instLabel = `${d.project_name} @ ${d.host_name}${d.instance_name ? ` (${d.instance_name})` : ''}`
      const localTarget = isLocalHost(d.host_id)
      all.push(
        {
          id: `dep-ssh-${d.id}`,
          module: 'projects',
          category: localTarget ? '本机服务' : 'Web SSH 终端',
          title: localTarget ? `打开本机部署目录 / 服务 · ${instLabel}` : `SSH 到实例目录 · ${instLabel}`,
          sub: d.remote_dir,
          icon: Terminal,
          run: () => openDeployTerminal(d),
        },
        {
          id: `dep-run-${d.id}`,
          module: 'projects',
          category: '实例发版',
          title: `发版 · ${instLabel}`,
          sub: `${d.process_mode} · ${d.remote_dir}`,
          icon: Zap,
          run: () => openDeploy(d, true),
        },
        {
          id: `dep-log-${d.id}`,
          module: 'projects',
          category: '实例日志',
          title: `查看实时日志 · ${instLabel}`,
          sub: d.service_name,
          icon: ScrollText,
          run: () => setLogTarget(d),
        },
        {
          id: `dep-env-${d.id}`,
          module: 'projects',
          category: '环境变量',
          title: `编辑环境变量 · ${instLabel}`,
          sub: '支持一键保存并同步重启',
          icon: KeyRound,
          run: () =>
            setEnvTarget({
              kind: 'deployment',
              deployment: d,
              project: projMap.get(d.project_id),
            }),
        },
        {
          id: `dep-caddy-${d.id}`,
          module: 'projects',
          category: 'Caddy 站点',
          title: `Caddy 反代编排 · ${instLabel}`,
          sub: d.caddy_config?.listen_addr || '未启用',
          icon: Globe,
          run: () => setCaddyTarget(d),
        },
      )
    }
    return all
  }, [deployments, hosts, inspectAll, openDeploy, openDeployTerminal, projects, setTab])
  useRegisterCommands('deploy', commands)

  // 每次只安排最近一项证据失效时的本地重算。没有轮询，切回休眠标签页时立即核对过期时间。
  const inspection = useMemo(() => {
    const now = Date.parse(overview?.sampled_at || '') + (reading ? elapsedReading(reading) : Infinity)
    return inspectionViews(reading ? overview : null, now, LOCAL_HOST_ID)
  }, [overview, reading, expiry])
  useEffect(() => {
    if (!Number.isFinite(inspection.wait)) return
    /** 无参数，无返回值或错误。只使本机展示失效，不发起任何远端操作。 */
    const expire = () => setExpiry(n => n + 1)
    const timer = window.setTimeout(expire, inspection.wait + 1)
    document.addEventListener('visibilitychange', expire)
    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', expire)
    }
  }, [inspection])
  const navItems: NavItem<DeployTab>[] = [
    {
      id: 'overview',
      label: '部署概览',
      icon: LayoutDashboard,
      badge: inspection.counts.problems,
      alert: true,
    },
    {
      id: 'hosts',
      label: '机器',
      icon: Server,
      section: '机器',
      badge: overview?.hosts_count || 0,
    },
    {
      id: 'deployments',
      label: '部署实例',
      section: '运行',
      icon: Layers,
      badge: runningDeployCount > 0 ? runningDeployCount : overview?.deployments?.length || 0,
      pulse: runningDeployCount > 0,
    },
    {
      id: 'init',
      label: '初始化脚本',
      icon: Wrench,
      section: '机器',
      badge: runningInitCount,
      pulse: runningInitCount > 0,
    },
    {
      id: 'cloudflare',
      label: 'Cloudflare DNS',
      icon: Cloud,
      section: '机器',
      dot: Boolean(cfConfig?.configured),
    },
  ]
  // 运行: instances, services, inspection · 机器: machines, init scripts, DNS.
  const ORDER: DeployTab[] = ['overview', 'deployments', 'hosts', 'init', 'cloudflare']
  navItems.sort((x, y) => ORDER.indexOf(x.id) - ORDER.indexOf(y.id))

  const footerExtra = shell.authStatus?.auto_inspect_minutes ? (
    <span className="shrink-0 rounded-sm bg-surface-sunken px-1.5 font-mono text-[11px] text-muted">{shell.authStatus.auto_inspect_minutes}m巡检</span>
  ) : null

  // Entity references in links (notifications, activity, workbench alerts) with module "deploy".
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent<{ module: string; tab?: string; ref: string }>).detail
      if (d.module !== 'deploy' || !d.ref) return
      if (d.tab === 'deployments') jumpTo('deployments', d.ref)
      else if (d.tab === 'hosts') openHost(d.ref)
      else if (d.tab === 'projects') showProject(d.ref)
    }
    window.addEventListener(openRefEvent(), on)
    return () => window.removeEventListener(openRefEvent(), on)
  }, [jumpTo, showProject, openHost])

  const instanceStats = useMemo(() => {
    const m = new Map<string, { total: number; running: number; bad: number; stopped: number; unknown: number }>()
    for (const d of overview?.deployments || []) {
      const s = m.get(d.project_id) || { total: 0, running: 0, bad: 0, stopped: 0, unknown: 0 }
      s.total++
      const view = inspection.views.get(d.id)
      // 进程运行与入口异常可以同时成立。停止和未知由各自的观察证据独立计数，不能依靠减法倒推。
      if (view?.problem) s.bad++
      if (view?.status === 'running') s.running++
      if (view?.status === 'stopped') s.stopped++
      if (!view || view.status === 'unknown') s.unknown++
      m.set(d.project_id, s)
    }
    return m
  }, [overview?.deployments, inspection])

  const renderProjectDeploy = (
    p: ProjectBasics,
    onProjectChanged: () => void,
    focusRef?: string,
    focusSeq?: number,
    extras?: ProjectDeployPanelExtras,
  ) => (
    <Suspense fallback={<div className="py-12 text-center text-xs text-muted">加载中...</div>}>
      <ProjectDeployPanel
        inspections={inspection.views}
        project={p}
        deployProject={projects.find((x) => x.id === p.id)}
        projects={projects}
        deployments={overview?.deployments || []}
        hosts={overview?.hosts || []}
        cfConfig={cfConfig}
        onRefresh={refreshAll}
        onProjectChanged={onProjectChanged}
        onOpenDeploy={openDeploy}
        onOpenBatchDeploy={(project, instances) => setBatchDeployTarget({ project, instances })}
        onOpenProjectEnv={(project) => setEnvTarget({ kind: 'project', project })}
        onOpenEnv={(dep, project) => setEnvTarget({ kind: 'deployment', deployment: dep, project })}
        onOpenLogs={setLogTarget}
        onOpenCaddy={setCaddyTarget}
        onOpenTerminal={openDeployTerminal}
        onOpenHost={openHost}
        onRequestConfirm={confirm}
        onNotify={notify}
        focusDeploymentId={focusRef?.startsWith('deploy:') ? focusRef.slice(7) : undefined}
        focusSeq={focusSeq}
        isRemoteRef={extras?.isRemoteRef}
        canCloneRemote={extras?.canCloneRemote}
        onCloneForDeploy={extras?.onCloneForDeploy}
        autoSetupSeq={extras?.autoSetupSeq}
      />
    </Suspense>
  )

  const page = (tab: DeployTab) => (
    <Suspense fallback={<div className="py-12 text-center text-xs text-muted">加载中...</div>}>
      {tab === 'overview' && (
        <OverviewPage
          data={overview}
          inspection={inspection}
          onRefresh={refreshAll}
          onOpenQuickDeploy={() => setQuickDeployOpen(true)}
          onOpenTerminal={(h) => openTerminalRef.current(h)}
          onOpenInit={setInitHost}
          onOpenDeploy={openDeploy}
          onOpenLogs={setLogTarget}
          onOpenCaddy={setCaddyTarget}
          onNotify={notify}
          onOpenHost={openHost}
          onOpenHostInstances={openHostInstances}
          onOpenProject={(id) => showProject(id)}
          onOpenProjects={() => openProjRef.current('', '')}
          onOpenPage={setTab}
        />
      )}
      {tab === 'hosts' && (
        <HostsPage
          hosts={overview?.hosts || []}
          deployments={overview?.deployments || []}
          onRefresh={refreshAll}
          onTasksChange={refreshInitTasks}
          onOpenTerminal={(h, opts) => openTerminalRef.current(h, opts)}
          onOpenInit={setInitHost}
          onOpenHeadscale={setHeadscaleHost}
          onOpenDashbordServer={setDashbordServerHost}
          onOpenProxyNode={setProxyNodeHost}
          onOpenTailnet={setTailnetHost}
          onOpenFrp={(h, mode) => setFrpTarget({ mode, hostId: h.id })}
          request={hostRequest}
          onRequestConfirm={confirm}
          onNotify={notify}
          onOpenInstances={openHostInstances}
        />
      )}
      {tab === 'deployments' && (
        <DeploymentsPage
          inspections={inspection.views}
          deployments={overview?.deployments || []}
          projects={projects}
          hosts={overview?.hosts || []}
          cfConfig={cfConfig}
          onRefresh={refreshAll}
          onOpenDeploy={openDeploy}
          onOpenBatchDeploy={(project, instances) => setBatchDeployTarget({ project, instances })}
          focusId={focus?.tab === 'deployments' ? focus.id : undefined}
          focusSeq={focus?.seq}
          onOpenProject={(projectId) => showProject(projectId)}
          hostFilter={hostFilter}
          onOpenHost={openHost}
          onOpenTerminal={openDeployTerminal}
          onOpenEnv={(dep, project) => setEnvTarget({ kind: 'deployment', deployment: dep, project })}
          onOpenLogs={setLogTarget}
          onOpenCaddy={setCaddyTarget}
          onOpenQuickDeploy={() => setQuickDeployOpen(true)}
          onRequestConfirm={confirm}
          onNotify={notify}
        />
      )}
      {tab === 'init' && (
        <InitScriptsPage
          hosts={overview?.hosts || []}
          tasks={initTasks}
          onTasksChange={refreshInitTasks}
          onHostsUpdated={refreshAll}
          onRequestConfirm={confirm}
          onNotify={notify}
        />
      )}
      {tab === 'cloudflare' && (
        <CloudflarePage hosts={overview?.hosts || []} cfConfig={cfConfig} onConfigUpdated={refreshCloudflare} onRequestConfirm={confirm} onNotify={notify} />
      )}
    </Suspense>
  )

  const overlays = (
    <>
      <LazyMount when={quickDeployOpen}>
        <QuickDeployModal
          open={quickDeployOpen}
          hosts={overview?.hosts || []}
          cfConfig={cfConfig}
          onClose={() => setQuickDeployOpen(false)}
          onDeployed={(dep) => {
            refreshAll()
            openDeploy(dep, true)
          }}
          onBatchDeployed={(proj, deps) => {
            refreshAll()
            setBatchDeployTarget({
              project: proj,
              instances: deps,
              autoStart: true,
            })
          }}
          onNotify={notify}
        />
      </LazyMount>

      <LazyMount when={Boolean(initHost)}>
        <HostInitModal host={initHost} tasks={initTasks} onTasksChange={refreshInitTasks} onClose={() => setInitHost(null)} onDone={refreshAll} />
      </LazyMount>
      <LazyMount when={Boolean(headscaleHost)}>
        <HeadscaleModal
          host={headscaleHost}
          tasks={initTasks}
          cfConfig={cfConfig}
          onTasksChange={refreshInitTasks}
          onClose={() => setHeadscaleHost(null)}
          onDone={refreshAll}
        />
      </LazyMount>
      <LazyMount when={Boolean(dashbordServerHost)}>
        <DashbordServerModal
          host={dashbordServerHost}
          tasks={initTasks}
          cfConfig={cfConfig}
          onTasksChange={refreshInitTasks}
          onClose={() => setDashbordServerHost(null)}
          onDone={refreshAll}
        />
      </LazyMount>
      <LazyMount when={Boolean(proxyNodeHost)}>
        <ProxyNodeModal host={proxyNodeHost} tasks={initTasks} onTasksChange={refreshInitTasks} onClose={() => setProxyNodeHost(null)} onDone={refreshAll} />
      </LazyMount>
      <LazyMount when={Boolean(frpTarget)}>
        <FrpInstallModal
          target={(() => {
            const h = frpTarget && overview?.hosts.find((x) => x.id === frpTarget.hostId)
            return h && frpTarget ? { mode: frpTarget.mode, host: h } : null
          })()}
          tasks={initTasks}
          cfConfig={cfConfig}
          returnTo={frpTarget?.from}
          onTasksChange={refreshInitTasks}
          onClose={() => setFrpTarget(null)}
          onDone={refreshAll}
        />
      </LazyMount>
      <LazyMount when={Boolean(tailnetHost)}>
        <TailnetJoinModal host={tailnetHost} tasks={initTasks} onTasksChange={refreshInitTasks} onClose={() => setTailnetHost(null)} onDone={refreshAll} />
      </LazyMount>

      <LazyMount when={Boolean(deployTarget)}>
        <DeployModal
          deployment={deployTarget?.dep || null}
          project={deployTarget ? projects.find((p) => p.id === deployTarget.dep.project_id) : undefined}
          deployTasks={deployTasks}
          autoStart={deployTarget?.autoStart || false}
          onTasksChange={refreshDeployTasks}
          onProjectUpdated={refreshAll}
          onClose={() => setDeployTarget(null)}
          onFinished={refreshAll}
        />
      </LazyMount>

      <LazyMount when={Boolean(batchDeployTarget)}>
        <BatchDeployModal
          project={batchDeployTarget?.project || null}
          instances={batchDeployTarget?.instances || []}
          deployTasks={deployTasks}
          autoStart={batchDeployTarget?.autoStart || false}
          onTasksChange={refreshDeployTasks}
          onClose={() => setBatchDeployTarget(null)}
          onFinished={refreshAll}
        />
      </LazyMount>

      <LazyMount when={Boolean(envTarget)}>
        <EnvQuickModal target={envTarget} onClose={() => setEnvTarget(null)} onSaved={refreshAll} onNotify={notify} />
      </LazyMount>

      <LazyMount when={Boolean(logTarget)}>
        <LogDrawer
          deployment={logTarget}
          mac={isLocalHost(logTarget?.host_id) ? hostInfo?.os === 'darwin' : hosts?.find((h) => h.id === logTarget?.host_id)?.os_family === 'darwin'}
          onClose={() => setLogTarget(null)}
        />
      </LazyMount>

      {caddyTarget && (
        <Suspense fallback={null}>
          <CaddyModal
            deployment={caddyTarget}
            cfConfig={cfConfig}
            onClose={() => setCaddyTarget(null)}
            onSaved={refreshAll}
            onOpenCloudflare={() => shell.openPanelSettings('cloudflare')}
          />
        </Suspense>
      )}
    </>
  )

  return {
    navItems,
    page,
    overlays,
    footerExtra,
    openQuickDeploy: () => setQuickDeployOpen(true),
    renderProjectDeploy,
    instanceStats,
    instanceStatsReady,
    refresh: refreshAll,
  }
}
