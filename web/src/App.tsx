import { lazy, Suspense, useCallback, useEffect, useRef, useState } from 'react'
import {
  AlertCircle,
  Box,
  CheckCircle2,
  Cloud,
  Layers,
  LayoutDashboard,
  Loader2,
  Lock,
  PanelLeftClose,
  PanelLeftOpen,
  Rocket,
  Search,
  Server,
  ShieldCheck,
  Wrench,
  X,
  Zap,
} from 'lucide-react'
import { api } from './api'
import { BatchDeployModal } from './components/BatchDeployModal'
import { ConfirmModal, type ConfirmState } from './components/ConfirmModal'
import { DeployModal } from './components/DeployModal'
import { EnvQuickModal } from './components/EnvQuickModal'
import { HostInitModal } from './components/HostInitModal'
import { LogDrawer } from './components/LogDrawer'
import { PanelSettingsModal } from './components/PanelSettingsModal'
import { QuickDeployModal } from './components/QuickDeployModal'
import { DeploymentsPage } from './pages/DeploymentsPage'
import { HostsPage } from './pages/HostsPage'
import { InitScriptsPage } from './pages/InitScriptsPage'
import { OverviewPage } from './pages/OverviewPage'
import { ProjectsPage } from './pages/ProjectsPage'
import type { AuthStatus, CloudflareConfig, Deployment, DeployTask, Host, InitTask, OverviewData, Project } from './types'

// Code-split heavy optional chunks (xterm terminal, Caddy editor, Cloudflare page, CommandPalette)
const TerminalModal = lazy(() => import('./components/TerminalModal'))
const CaddyModal = lazy(() => import('./components/CaddyModal').then((m) => ({ default: m.CaddyModal })))
const CloudflarePage = lazy(() => import('./pages/CloudflarePage').then((m) => ({ default: m.CloudflarePage })))
const CommandPalette = lazy(() => import('./components/CommandPalette').then((m) => ({ default: m.CommandPalette })))

type NavTab = 'overview' | 'hosts' | 'projects' | 'deployments' | 'init' | 'cloudflare'
const VALID_TABS: NavTab[] = ['overview', 'hosts', 'projects', 'deployments', 'init', 'cloudflare']

function initialTabFromHash(): NavTab {
  const h = window.location.hash.replace(/^#\/?/, '') as NavTab
  return VALID_TABS.includes(h) ? h : 'overview'
}

interface ToastItem {
  id: number
  msg: string
  isError?: boolean
}

export default function App() {
  const [tab, setTabState] = useState<NavTab>(initialTabFromHash)
  const setTab = useCallback((next: NavTab) => {
    setTabState(next)
    if (window.location.hash !== `#${next}`) {
      window.history.replaceState(null, '', `#${next}`)
    }
  }, [])

  const [sidebarCollapsed, setSidebarCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem('dashbord_sidebar_collapsed') === '1'
    } catch {
      return false
    }
  })
  const toggleSidebar = () => {
    setSidebarCollapsed((prev) => {
      const next = !prev
      try {
        localStorage.setItem('dashbord_sidebar_collapsed', next ? '1' : '0')
      } catch {
        // ignore
      }
      return next
    })
  }

  // Auth & Panel settings
  const [authStatus, setAuthStatus] = useState<AuthStatus | null>(null)
  const [authChecked, setAuthChecked] = useState(false)
  const [loginPwd, setLoginPwd] = useState('')
  const [loggingIn, setLoggingIn] = useState(false)
  const [loginErr, setLoginErr] = useState('')
  const [panelSettingsOpen, setPanelSettingsOpen] = useState(false)

  // Core data & stacked toast queue
  const [overview, setOverview] = useState<OverviewData | null>(null)
  const [projects, setProjects] = useState<Project[]>([])
  const [initTasks, setInitTasks] = useState<InitTask[]>([])
  const [deployTasks, setDeployTasks] = useState<DeployTask[]>([])
  const [cfConfig, setCFConfig] = useState<CloudflareConfig | null>(null)
  const [toasts, setToasts] = useState<ToastItem[]>([])
  const toastSeqRef = useRef(1)
  const prevRunningInitRef = useRef<Set<string>>(new Set())
  const prevRunningDeployRef = useRef<Set<string>>(new Set())

  // Global interactive modals / drawers
  const [cmdOpen, setCmdOpen] = useState(false)
  const [confirmState, setConfirmState] = useState<ConfirmState | null>(null)
  const [quickDeployOpen, setQuickDeployOpen] = useState(false)
  const [terminalHost, setTerminalHost] = useState<Host | null>(null)
  const [initHost, setInitHost] = useState<Host | null>(null)
  const [deployTarget, setDeployTarget] = useState<{ dep: Deployment; autoStart: boolean } | null>(null)
  const [batchDeployTarget, setBatchDeployTarget] = useState<{ project: Project; instances: Deployment[]; autoStart?: boolean } | null>(null)
  const [envTarget, setEnvTarget] = useState<
    { kind: 'project'; project: Project } | { kind: 'deployment'; deployment: Deployment; project?: Project } | null
  >(null)
  const [logTarget, setLogTarget] = useState<Deployment | null>(null)
  const [caddyTarget, setCaddyTarget] = useState<Deployment | null>(null)

  const notify = useCallback((msg: string, isError = false) => {
    const id = toastSeqRef.current++
    setToasts((prev) => [...prev.slice(-3), { id, msg, isError }])
    setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id))
    }, 4500)
  }, [])

  // Global Cmd+K / Ctrl+K shortcut
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setCmdOpen((v) => !v)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  const refreshAuth = useCallback(async () => {
    try {
      const st = await api<AuthStatus>('/api/auth/status')
      setAuthStatus(st)
      return st
    } catch {
      return null
    } finally {
      setAuthChecked(true)
    }
  }, [])

  const refreshCloudflare = useCallback(async () => {
    try {
      const cfg = await api<CloudflareConfig>('/api/cloudflare/config')
      setCFConfig(cfg)
    } catch {
      // ignore
    }
  }, [])

  const refreshAll = useCallback(async () => {
    try {
      const [ov, projs] = await Promise.all([api<OverviewData>('/api/overview'), api<Project[]>('/api/projects')])
      setOverview(ov)
      setProjects(projs)
    } catch (e: any) {
      if (String(e.message).includes('口令')) {
        refreshAuth()
        return
      }
      notify('加载数据失败: ' + e.message, true)
    }
  }, [notify, refreshAuth])

  const refreshInitTasks = useCallback(async () => {
    try {
      const list = await api<InitTask[]>('/api/init-tasks')
      setInitTasks(list)

      const prevRunning = prevRunningInitRef.current
      let anyJustCompleted = false
      for (const t of list) {
        if (prevRunning.has(t.id) && t.status !== 'running') {
          anyJustCompleted = true
          if (t.status === 'success') {
            notify(`后台初始化已完成：${t.host_name}`)
          } else if (t.status === 'error') {
            notify(`后台初始化出错：${t.host_name} (${t.error || '请查看日志'})`, true)
          }
        }
      }
      prevRunningInitRef.current = new Set(list.filter((t) => t.status === 'running').map((t) => t.id))
      if (anyJustCompleted) {
        refreshAll()
      }
    } catch {
      // ignore
    }
  }, [notify, refreshAll])

  const refreshDeployTasks = useCallback(async () => {
    try {
      const list = await api<DeployTask[]>('/api/deploy-tasks')
      setDeployTasks(list)

      const prevRunning = prevRunningDeployRef.current
      let anyJustCompleted = false
      for (const t of list) {
        if (prevRunning.has(t.id) && t.status !== 'running') {
          anyJustCompleted = true
          if (t.status === 'success') {
            notify(`发布完成：${t.title}`)
          } else if (t.status === 'error') {
            notify(`发布失败：${t.title} (${t.error || '请查看日志'})`, true)
          }
        }
      }
      prevRunningDeployRef.current = new Set(list.filter((t) => t.status === 'running').map((t) => t.id))
      if (anyJustCompleted) {
        refreshAll()
      }
    } catch {
      // ignore
    }
  }, [notify, refreshAll])

  useEffect(() => {
    refreshAuth().then((st) => {
      if (!st || !st.auth_required || st.authenticated) {
        refreshAll()
        refreshInitTasks()
        refreshDeployTasks()
        refreshCloudflare()
      }
    })
  }, [refreshAuth, refreshAll, refreshInitTasks, refreshDeployTasks, refreshCloudflare])

  const runningInitCount = initTasks.filter((t) => t.status === 'running').length
  const runningDeployCount = deployTasks.filter((t) => t.status === 'running').length

  useEffect(() => {
    if (runningInitCount === 0 && runningDeployCount === 0) return
    const timer = setInterval(() => {
      if (runningInitCount > 0) refreshInitTasks()
      if (runningDeployCount > 0) refreshDeployTasks()
    }, 2500)
    return () => clearInterval(timer)
  }, [runningInitCount, runningDeployCount, refreshInitTasks, refreshDeployTasks])

  const openDeploy = useCallback((dep: Deployment, autoStart = false) => {
    setDeployTarget({ dep, autoStart })
  }, [])

  const reopenRunningDeployTask = (task: DeployTask) => {
    const allDeps = overview?.deployments || []
    if (task.kind === 'batch') {
      const proj = projects.find((p) => p.id === task.project_id)
      if (proj) {
        const insts = allDeps.filter((d) => d.project_id === proj.id)
        setBatchDeployTarget({ project: proj, instances: insts, autoStart: false })
      }
    } else if (task.deployment_id) {
      const dep = allDeps.find((d) => d.id === task.deployment_id)
      if (dep) {
        setDeployTarget({ dep, autoStart: false })
      }
    }
  }

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    setLoggingIn(true)
    setLoginErr('')
    try {
      await api('/api/auth/login', {
        method: 'POST',
        body: JSON.stringify({ password: loginPwd }),
      })
      setLoginPwd('')
      await refreshAuth()
      refreshAll()
      refreshInitTasks()
      refreshDeployTasks()
      refreshCloudflare()
    } catch (err: any) {
      setLoginErr(err.message || '口令验证失败')
    } finally {
      setLoggingIn(false)
    }
  }

  // Render Lock Screen if authentication is required and session is unauthenticated
  if (authChecked && authStatus?.auth_required && !authStatus.authenticated) {
    return (
      <div className="flex h-screen w-screen items-center justify-center bg-slate-950 p-4 text-slate-100">
        <form
          onSubmit={handleLogin}
          className="w-full max-w-sm space-y-4 rounded-2xl border border-slate-800 bg-slate-900 p-6 shadow-2xl"
        >
          <div className="flex items-center gap-3">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-indigo-600 shadow-md shadow-indigo-600/30">
              <Lock className="h-5 w-5 text-white" />
            </div>
            <div>
              <div className="text-base font-bold text-white">解锁 Dashbord 运维面板</div>
              <div className="text-xs text-slate-400">请输入面板访问口令以继续操作</div>
            </div>
          </div>

          <div>
            <input
              autoFocus
              required
              type="password"
              value={loginPwd}
              onChange={(e) => setLoginPwd(e.target.value)}
              placeholder="访问口令..."
              className="ui-input"
            />
            {loginErr && <div className="mt-1.5 text-xs text-rose-400">{loginErr}</div>}
          </div>

          <button
            type="submit"
            disabled={loggingIn || !loginPwd.trim()}
            className="flex h-9 w-full items-center justify-center gap-2 rounded-lg bg-indigo-600 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {loggingIn && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            验证并进入面板
          </button>
        </form>
      </div>
    )
  }

  const navItems: { id: NavTab; label: string; icon: any; badge?: number; pulse?: boolean; dot?: boolean }[] = [
    { id: 'overview', label: '巡检与恢复大盘', icon: LayoutDashboard, badge: overview?.stopped_deps || 0 },
    { id: 'hosts', label: '机器管理', icon: Server, badge: overview?.hosts_count || 0 },
    { id: 'projects', label: '服务与产物库', icon: Box, badge: projects.length },
    {
      id: 'deployments',
      label: '部署实例矩阵',
      icon: Layers,
      badge: runningDeployCount > 0 ? runningDeployCount : overview?.deployments?.length || 0,
      pulse: runningDeployCount > 0,
    },
    { id: 'init', label: '新机初始化脚本', icon: Wrench, badge: runningInitCount, pulse: runningInitCount > 0 },
    { id: 'cloudflare', label: 'Cloudflare DNS', icon: Cloud, dot: Boolean(cfConfig?.configured) },
  ]

  return (
    <div className="flex h-screen w-screen overflow-hidden bg-slate-950 text-slate-100">
      {/* Collapsible Sidebar */}
      <aside
        className={`flex h-full shrink-0 flex-col border-r border-slate-800/80 bg-slate-900/70 transition-all duration-200 ${
          sidebarCollapsed ? 'w-16' : 'w-60'
        }`}
      >
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-slate-800/80 px-3.5 py-4">
          <div className="flex min-w-0 items-center gap-2.5">
            <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-indigo-600 shadow-md shadow-indigo-600/30">
              <Rocket className="h-4 w-4 text-white" />
            </div>
            {!sidebarCollapsed && (
              <div className="min-w-0">
                <div className="truncate text-sm font-bold tracking-tight text-white">Dashbord</div>
                <div className="truncate text-[10px] text-slate-400">本地无 Agent 部署面板</div>
              </div>
            )}
          </div>
          <button
            type="button"
            onClick={toggleSidebar}
            title={sidebarCollapsed ? '展开侧边栏' : '收起侧边栏（适合分屏小窗口）'}
            className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg text-slate-400 hover:bg-slate-800 hover:text-slate-200"
          >
            {sidebarCollapsed ? <PanelLeftOpen className="h-4 w-4" /> : <PanelLeftClose className="h-4 w-4" />}
          </button>
        </div>

        <div className="shrink-0 space-y-2 px-2.5 pt-3">
          <button
            onClick={() => setQuickDeployOpen(true)}
            title="一键快速部署新服务"
            className="flex h-9 w-full items-center justify-center gap-2 whitespace-nowrap rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 px-2.5 text-xs font-semibold text-white shadow-md shadow-indigo-600/20 transition hover:from-indigo-500 hover:to-violet-500"
          >
            <Zap className="h-3.5 w-3.5 shrink-0" />
            {!sidebarCollapsed && <span>一键快速部署新服务</span>}
          </button>

          <button
            type="button"
            onClick={() => setCmdOpen(true)}
            title="全局快捷命令面板 (⌘K)"
            className="flex h-8 w-full items-center justify-between gap-2 rounded-lg border border-slate-800 bg-slate-950/70 px-2.5 text-[11px] text-slate-400 transition hover:border-slate-700 hover:text-slate-200"
          >
            <span className="flex items-center gap-2 truncate">
              <Search className="h-3.5 w-3.5 shrink-0 text-slate-500" />
              {!sidebarCollapsed && <span>快捷搜索 / 跳转...</span>}
            </span>
            {!sidebarCollapsed && (
              <kbd className="rounded border border-slate-800 bg-slate-900 px-1 font-mono text-[10px] text-slate-500">⌘K</kbd>
            )}
          </button>
        </div>

        <nav className="min-h-0 flex-1 space-y-1 overflow-y-auto p-2.5">
          {navItems.map((item) => {
            const Icon = item.icon
            const active = tab === item.id
            return (
              <button
                key={item.id}
                onClick={() => setTab(item.id)}
                title={sidebarCollapsed ? item.label : undefined}
                className={`flex h-9 w-full items-center ${
                  sidebarCollapsed ? 'justify-center px-0' : 'justify-between px-3'
                } gap-2 rounded-lg text-xs font-medium transition ${
                  active
                    ? 'bg-indigo-600/20 text-indigo-300 ring-1 ring-inset ring-indigo-500/30'
                    : 'text-slate-400 hover:bg-slate-800/70 hover:text-slate-200'
                }`}
              >
                <span className="flex min-w-0 items-center gap-2.5">
                  <Icon className="h-4 w-4 shrink-0" />
                  {!sidebarCollapsed && <span className="truncate">{item.label}</span>}
                </span>
                {!sidebarCollapsed &&
                  (item.pulse && item.badge ? (
                    <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-indigo-500/25 px-1.5 py-0.5 font-mono text-[10px] text-indigo-200">
                      <Loader2 className="h-2.5 w-2.5 animate-spin" />
                      {item.badge}
                    </span>
                  ) : item.badge !== undefined && item.badge > 0 ? (
                    <span
                      className={`shrink-0 rounded-full px-1.5 py-0.5 font-mono text-[10px] tabular-nums ${
                        item.id === 'overview' && item.badge > 0
                          ? 'bg-rose-500/25 text-rose-300'
                          : 'bg-slate-800 text-slate-400'
                      }`}
                    >
                      {item.badge}
                    </span>
                  ) : item.dot ? (
                    <span className="h-2 w-2 shrink-0 rounded-full bg-emerald-400" title="已配置" />
                  ) : null)}
              </button>
            )
          })}
        </nav>

        {/* Global Background Deploy & Init Task Indicators */}
        {!sidebarCollapsed && (runningDeployCount > 0 || runningInitCount > 0) && (
          <div className="shrink-0 space-y-2 px-2.5 pb-2.5">
            {runningDeployCount > 0 && (
              <button
                onClick={() => {
                  const first = deployTasks.find((t) => t.status === 'running')
                  if (first) reopenRunningDeployTask(first)
                }}
                className="flex w-full items-center gap-2 rounded-xl border border-emerald-500/40 bg-emerald-500/15 px-3 py-2 text-left text-[11px] text-emerald-200 transition hover:bg-emerald-500/25"
              >
                <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-emerald-400" />
                <div className="min-w-0 flex-1">
                  <div className="font-semibold">后台发布运行中 ({runningDeployCount})</div>
                  <div className="truncate text-[10px] text-emerald-300/80">
                    {deployTasks
                      .filter((t) => t.status === 'running')
                      .map((t) => t.title)
                      .join(' · ')}
                  </div>
                </div>
              </button>
            )}
            {runningInitCount > 0 && (
              <button
                onClick={() => setTab('init')}
                className="flex w-full items-center gap-2 rounded-xl border border-indigo-500/40 bg-indigo-500/15 px-3 py-2 text-left text-[11px] text-indigo-200 transition hover:bg-indigo-500/25"
              >
                <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-indigo-400" />
                <div className="min-w-0 flex-1">
                  <div className="font-semibold">后台初始化运行中 ({runningInitCount})</div>
                  <div className="truncate text-[10px] text-indigo-300/80">
                    {initTasks
                      .filter((t) => t.status === 'running')
                      .map((t) => t.host_name)
                      .join(' / ')}
                  </div>
                </div>
              </button>
            )}
          </div>
        )}

        <div className="shrink-0 border-t border-slate-800/80 px-3 py-2.5 text-[11px] text-slate-500">
          <button
            type="button"
            onClick={() => setPanelSettingsOpen(true)}
            title="面板访问口令锁与后台定时巡检设置"
            className={`flex w-full items-center ${
              sidebarCollapsed ? 'justify-center' : 'justify-between'
            } rounded-lg px-1.5 py-1 text-left transition hover:bg-slate-800/70 hover:text-slate-300`}
          >
            <span className="flex min-w-0 items-center gap-1.5">
              <ShieldCheck
                className={`h-3.5 w-3.5 shrink-0 ${
                  authStatus?.auth_required ? 'text-emerald-400' : 'text-slate-400'
                }`}
              />
              {!sidebarCollapsed && <span className="truncate">无 Agent · 直连 / 跳板隧道</span>}
            </span>
            {!sidebarCollapsed && authStatus?.auto_inspect_minutes ? (
              <span className="shrink-0 rounded bg-cyan-500/15 px-1 font-mono text-[9px] text-cyan-300">
                {authStatus.auto_inspect_minutes}m巡检
              </span>
            ) : null}
          </button>
        </div>
      </aside>

      {/* Main Content */}
      <main className="min-w-0 flex-1 overflow-y-auto px-6 py-6 lg:px-8">
        <div className="mx-auto w-full max-w-7xl pb-10">
          {tab === 'overview' && (
            <OverviewPage
              data={overview}
              onRefresh={refreshAll}
              onOpenQuickDeploy={() => setQuickDeployOpen(true)}
              onOpenTerminal={setTerminalHost}
              onOpenInit={setInitHost}
              onOpenDeploy={openDeploy}
              onOpenLogs={setLogTarget}
              onOpenCaddy={setCaddyTarget}
              onNotify={notify}
            />
          )}
          {tab === 'hosts' && (
            <HostsPage
              hosts={overview?.hosts || []}
              deployments={overview?.deployments || []}
              onRefresh={refreshAll}
              onOpenTerminal={setTerminalHost}
              onOpenInit={setInitHost}
              onRequestConfirm={setConfirmState}
              onNotify={notify}
            />
          )}
          {tab === 'projects' && (
            <ProjectsPage
              projects={projects}
              deployments={overview?.deployments || []}
              onRefresh={refreshAll}
              onOpenEnv={(p) => setEnvTarget({ kind: 'project', project: p })}
              onRequestConfirm={setConfirmState}
              onNotify={notify}
            />
          )}
          {tab === 'deployments' && (
            <DeploymentsPage
              deployments={overview?.deployments || []}
              projects={projects}
              hosts={overview?.hosts || []}
              onRefresh={refreshAll}
              onOpenDeploy={openDeploy}
              onOpenBatchDeploy={(project, instances) => setBatchDeployTarget({ project, instances })}
              onOpenEnv={(dep, project) => setEnvTarget({ kind: 'deployment', deployment: dep, project })}
              onOpenLogs={setLogTarget}
              onOpenCaddy={setCaddyTarget}
              onRequestConfirm={setConfirmState}
              onNotify={notify}
            />
          )}
          {tab === 'init' && (
            <InitScriptsPage
              hosts={overview?.hosts || []}
              tasks={initTasks}
              onTasksChange={refreshInitTasks}
              onHostsUpdated={refreshAll}
              onRequestConfirm={setConfirmState}
              onNotify={notify}
            />
          )}
          {tab === 'cloudflare' && (
            <Suspense fallback={<div className="py-12 text-center text-xs text-slate-500">加载中...</div>}>
              <CloudflarePage
                hosts={overview?.hosts || []}
                cfConfig={cfConfig}
                onConfigUpdated={refreshCloudflare}
                onRequestConfirm={setConfirmState}
                onNotify={notify}
              />
            </Suspense>
          )}
        </div>
      </main>

      {/* Stacked Toast Queue */}
      {toasts.length > 0 && (
        <div className="fixed bottom-5 right-5 z-[80] flex max-w-md flex-col gap-2">
          {toasts.map((t) => (
            <div
              key={t.id}
              className={`flex items-start gap-2.5 rounded-xl border px-4 py-3 text-xs font-medium shadow-2xl backdrop-blur-md ${
                t.isError
                  ? 'border-rose-500/40 bg-rose-950/95 text-rose-200'
                  : 'border-emerald-500/40 bg-slate-900/95 text-emerald-200'
              }`}
            >
              {t.isError ? (
                <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-rose-400" />
              ) : (
                <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-emerald-400" />
              )}
              <span className="flex-1 leading-relaxed">{t.msg}</span>
              <button
                type="button"
                onClick={() => setToasts((prev) => prev.filter((x) => x.id !== t.id))}
                className="shrink-0 rounded p-0.5 opacity-60 hover:opacity-100"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          ))}
        </div>
      )}

      {/* Global Interactive Modals / Drawers */}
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
          setBatchDeployTarget({ project: proj, instances: deps, autoStart: true })
        }}
        onNotify={notify}
      />

      {terminalHost && (
        <Suspense fallback={null}>
          <TerminalModal host={terminalHost} onClose={() => setTerminalHost(null)} />
        </Suspense>
      )}

      <HostInitModal
        host={initHost}
        tasks={initTasks}
        onTasksChange={refreshInitTasks}
        onClose={() => setInitHost(null)}
        onDone={refreshAll}
      />

      <DeployModal
        deployment={deployTarget?.dep || null}
        deployTasks={deployTasks}
        autoStart={deployTarget?.autoStart || false}
        onTasksChange={refreshDeployTasks}
        onClose={() => setDeployTarget(null)}
        onFinished={refreshAll}
      />

      <BatchDeployModal
        project={batchDeployTarget?.project || null}
        instances={batchDeployTarget?.instances || []}
        deployTasks={deployTasks}
        autoStart={batchDeployTarget?.autoStart || false}
        onTasksChange={refreshDeployTasks}
        onClose={() => setBatchDeployTarget(null)}
        onFinished={refreshAll}
      />

      <EnvQuickModal
        target={envTarget}
        onClose={() => setEnvTarget(null)}
        onSaved={refreshAll}
        onNotify={notify}
      />

      <LogDrawer deployment={logTarget} onClose={() => setLogTarget(null)} />

      {caddyTarget && (
        <Suspense fallback={null}>
          <CaddyModal
            deployment={caddyTarget}
            cfConfig={cfConfig}
            onClose={() => setCaddyTarget(null)}
            onSaved={refreshAll}
            onOpenCloudflare={() => setTab('cloudflare')}
          />
        </Suspense>
      )}

      {cmdOpen && (
        <Suspense fallback={null}>
          <CommandPalette
            open={cmdOpen}
            hosts={overview?.hosts || []}
            projects={projects}
            deployments={overview?.deployments || []}
            onClose={() => setCmdOpen(false)}
            onNavigate={(next) => setTab(next)}
            onQuickDeploy={() => setQuickDeployOpen(true)}
            onInspectAll={async () => {
              notify('正在执行全量巡检...')
              await api('/api/inspect-all', { method: 'POST' }).catch((e) => notify(e.message, true))
              refreshAll()
              notify('全量巡检已完成')
            }}
            onOpenTerminal={setTerminalHost}
            onOpenDeploy={openDeploy}
            onOpenLogs={setLogTarget}
            onOpenCaddy={setCaddyTarget}
            onOpenEnv={(d, p) => setEnvTarget({ kind: 'deployment', deployment: d, project: p })}
          />
        </Suspense>
      )}

      <PanelSettingsModal
        open={panelSettingsOpen}
        authStatus={authStatus}
        onClose={() => setPanelSettingsOpen(false)}
        onUpdated={refreshAuth}
        onNotify={notify}
      />

      <ConfirmModal state={confirmState} onClose={() => setConfirmState(null)} />
    </div>
  )
}
