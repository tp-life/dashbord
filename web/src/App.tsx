import { useCallback, useEffect, useRef, useState } from 'react'
import {
  AlertCircle,
  Box,
  CheckCircle2,
  Cloud,
  Layers,
  LayoutDashboard,
  Loader2,
  Rocket,
  Server,
  Wrench,
  X,
  Zap,
} from 'lucide-react'
import { api } from './api'
import { BatchDeployModal } from './components/BatchDeployModal'
import { CaddyModal } from './components/CaddyModal'
import { DeployModal } from './components/DeployModal'
import { EnvQuickModal } from './components/EnvQuickModal'
import { HostInitModal } from './components/HostInitModal'
import { LogDrawer } from './components/LogDrawer'
import { QuickDeployModal } from './components/QuickDeployModal'
import { TerminalModal } from './components/TerminalModal'
import { CloudflarePage } from './pages/CloudflarePage'
import { DeploymentsPage } from './pages/DeploymentsPage'
import { HostsPage } from './pages/HostsPage'
import { InitScriptsPage } from './pages/InitScriptsPage'
import { OverviewPage } from './pages/OverviewPage'
import { ProjectsPage } from './pages/ProjectsPage'
import type { CloudflareConfig, Deployment, Host, InitTask, OverviewData, Project } from './types'

type NavTab = 'overview' | 'hosts' | 'projects' | 'deployments' | 'init' | 'cloudflare'
const VALID_TABS: NavTab[] = ['overview', 'hosts', 'projects', 'deployments', 'init', 'cloudflare']

function initialTabFromHash(): NavTab {
  const h = window.location.hash.replace(/^#\/?/, '') as NavTab
  return VALID_TABS.includes(h) ? h : 'overview'
}

export default function App() {
  const [tab, setTabState] = useState<NavTab>(initialTabFromHash)
  const setTab = useCallback((next: NavTab) => {
    setTabState(next)
    if (window.location.hash !== `#${next}`) {
      window.history.replaceState(null, '', `#${next}`)
    }
  }, [])
  const [overview, setOverview] = useState<OverviewData | null>(null)
  const [projects, setProjects] = useState<Project[]>([])
  const [initTasks, setInitTasks] = useState<InitTask[]>([])
  const [cfConfig, setCFConfig] = useState<CloudflareConfig | null>(null)
  const [toast, setToast] = useState<{ msg: string; isError?: boolean } | null>(null)
  const prevRunningIdsRef = useRef<Set<string>>(new Set())

  // Global interactive drawers / modals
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
    setToast({ msg, isError })
    setTimeout(() => {
      setToast((cur) => (cur?.msg === msg ? null : cur))
    }, 4500)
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
      notify('加载数据失败: ' + e.message, true)
    }
  }, [notify])

  const refreshInitTasks = useCallback(async () => {
    try {
      const list = await api<InitTask[]>('/api/init-tasks')
      setInitTasks(list)

      // Detect newly completed background init tasks even when user switched to another tab
      const prevRunning = prevRunningIdsRef.current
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
      prevRunningIdsRef.current = new Set(list.filter((t) => t.status === 'running').map((t) => t.id))
      if (anyJustCompleted) {
        refreshAll()
      }
    } catch {
      // ignore
    }
  }, [notify, refreshAll])

  useEffect(() => {
    refreshAll()
    refreshInitTasks()
    refreshCloudflare()
  }, [refreshAll, refreshInitTasks, refreshCloudflare])

  // Poll background init tasks while at least one is running so global sidebar & completion toasts stay live
  const runningInitCount = initTasks.filter((t) => t.status === 'running').length
  useEffect(() => {
    if (runningInitCount === 0) return
    const timer = setInterval(() => {
      refreshInitTasks()
    }, 2500)
    return () => clearInterval(timer)
  }, [runningInitCount, refreshInitTasks])

  const openDeploy = useCallback((dep: Deployment, autoStart = false) => {
    setDeployTarget({ dep, autoStart })
  }, [])

  const navItems: { id: NavTab; label: string; icon: any; badge?: number; pulse?: boolean; dot?: boolean }[] = [
    { id: 'overview', label: '巡检与恢复大盘', icon: LayoutDashboard, badge: overview?.stopped_deps || 0 },
    { id: 'hosts', label: '机器管理', icon: Server, badge: overview?.hosts_count || 0 },
    { id: 'projects', label: '服务与产物库', icon: Box, badge: projects.length },
    { id: 'deployments', label: '部署实例矩阵', icon: Layers, badge: overview?.deployments?.length || 0 },
    { id: 'init', label: '新机初始化脚本', icon: Wrench, badge: runningInitCount, pulse: runningInitCount > 0 },
    { id: 'cloudflare', label: 'Cloudflare DNS', icon: Cloud, dot: Boolean(cfConfig?.configured) },
  ]

  return (
    <div className="flex h-screen w-screen overflow-hidden bg-slate-950 text-slate-100">
      {/* Sidebar (fixed height, never scrolls away) */}
      <aside className="flex h-full w-60 shrink-0 flex-col border-r border-slate-800/80 bg-slate-900/70">
        <div className="flex shrink-0 items-center gap-2.5 border-b border-slate-800/80 px-5 py-4">
          <div className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-indigo-600 shadow-md shadow-indigo-600/30">
            <Rocket className="h-4 w-4 text-white" />
          </div>
          <div className="min-w-0">
            <div className="truncate text-sm font-bold tracking-tight text-white">Dashbord</div>
            <div className="truncate text-[10px] text-slate-400">本地无 Agent 部署运维面板</div>
          </div>
        </div>

        <div className="shrink-0 px-3 pt-3">
          <button
            onClick={() => setQuickDeployOpen(true)}
            className="flex h-9 w-full items-center justify-center gap-2 whitespace-nowrap rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 px-3 text-xs font-semibold text-white shadow-md shadow-indigo-600/20 transition hover:from-indigo-500 hover:to-violet-500"
          >
            <Zap className="h-3.5 w-3.5 shrink-0" />
            一键快速部署新服务
          </button>
        </div>

        <nav className="min-h-0 flex-1 space-y-1 overflow-y-auto p-3">
          {navItems.map((item) => {
            const Icon = item.icon
            const active = tab === item.id
            return (
              <button
                key={item.id}
                onClick={() => setTab(item.id)}
                className={`flex h-9 w-full items-center justify-between gap-2 rounded-lg px-3 text-xs font-medium transition ${
                  active
                    ? 'bg-indigo-600/20 text-indigo-300 ring-1 ring-inset ring-indigo-500/30'
                    : 'text-slate-400 hover:bg-slate-800/70 hover:text-slate-200'
                }`}
              >
                <span className="flex min-w-0 items-center gap-2.5">
                  <Icon className="h-4 w-4 shrink-0" />
                  <span className="truncate">{item.label}</span>
                </span>
                {item.pulse && item.badge ? (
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
                ) : null}
              </button>
            )
          })}
        </nav>

        {/* Global Background Init Task Indicator (visible on any tab!) */}
        {runningInitCount > 0 && (
          <div className="shrink-0 px-3 pb-3">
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
          </div>
        )}

        <div className="shrink-0 border-t border-slate-800/80 px-4 py-3 text-[11px] text-slate-500">
          <div className="truncate">运行模式：Mac 本机直连 SSH</div>
          <div className="mt-0.5 truncate font-mono text-[10px] text-slate-600">~/.dashbord/artifacts</div>
        </div>
      </aside>

      {/* Main Content (min-w-0 prevents wide tables/code blocks from overflowing the viewport) */}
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
              onRefresh={refreshAll}
              onOpenTerminal={setTerminalHost}
              onOpenInit={setInitHost}
              onNotify={notify}
            />
          )}
          {tab === 'projects' && (
            <ProjectsPage
              projects={projects}
              onRefresh={refreshAll}
              onOpenEnv={(p) => setEnvTarget({ kind: 'project', project: p })}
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
              onNotify={notify}
            />
          )}
          {tab === 'init' && (
            <InitScriptsPage
              hosts={overview?.hosts || []}
              tasks={initTasks}
              onTasksChange={refreshInitTasks}
              onHostsUpdated={refreshAll}
              onNotify={notify}
            />
          )}
          {tab === 'cloudflare' && (
            <CloudflarePage
              hosts={overview?.hosts || []}
              cfConfig={cfConfig}
              onConfigUpdated={refreshCloudflare}
              onNotify={notify}
            />
          )}
        </div>
      </main>

      {/* Global Toast */}
      {toast && (
        <div
          className={`fixed bottom-5 right-5 z-[60] flex max-w-md items-start gap-2.5 rounded-xl border px-4 py-3 text-xs font-medium shadow-2xl backdrop-blur-md ${
            toast.isError
              ? 'border-rose-500/40 bg-rose-950/95 text-rose-200'
              : 'border-emerald-500/40 bg-slate-900/95 text-emerald-200'
          }`}
        >
          {toast.isError ? (
            <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-rose-400" />
          ) : (
            <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-emerald-400" />
          )}
          <span className="flex-1 leading-relaxed">{toast.msg}</span>
          <button
            type="button"
            onClick={() => setToast(null)}
            className="shrink-0 rounded p-0.5 opacity-60 hover:opacity-100"
          >
            <X className="h-3.5 w-3.5" />
          </button>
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
      <TerminalModal host={terminalHost} onClose={() => setTerminalHost(null)} />
      <HostInitModal
        host={initHost}
        tasks={initTasks}
        onTasksChange={refreshInitTasks}
        onClose={() => setInitHost(null)}
        onDone={refreshAll}
      />
      <DeployModal
        deployment={deployTarget?.dep || null}
        autoStart={deployTarget?.autoStart || false}
        onClose={() => setDeployTarget(null)}
        onFinished={refreshAll}
      />
      <BatchDeployModal
        project={batchDeployTarget?.project || null}
        instances={batchDeployTarget?.instances || []}
        autoStart={batchDeployTarget?.autoStart || false}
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
      <CaddyModal
        deployment={caddyTarget}
        cfConfig={cfConfig}
        onClose={() => setCaddyTarget(null)}
        onSaved={refreshAll}
        onOpenCloudflare={() => setTab('cloudflare')}
      />
    </div>
  )
}
