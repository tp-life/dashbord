import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Box,
  Cloud,
  Globe,
  KeyRound,
  Layers,
  LayoutDashboard,
  Loader2,
  RefreshCw,
  ScrollText,
  Server,
  Terminal,
  Wrench,
  Zap,
} from 'lucide-react'
import { api } from '../../api'
import { initialTab, readHash, writeHash } from '../../shell/hash'
import { PanelSettingsFooter, ShellLayout, SidebarNav, type NavItem } from '../../shell/Layout'
import { useRegisterCommands, useShell, type CommandItem } from '../../shell/context'
import type { CloudflareConfig, Deployment, DeployTask, Host, InitTask, OverviewData, Project } from '../../types'
import { BatchDeployModal } from './components/BatchDeployModal'
import { DeployModal } from './components/DeployModal'
import { EnvQuickModal } from './components/EnvQuickModal'
import { HeadscaleModal } from './components/HeadscaleModal'
import { ProxyNodeModal } from './components/ProxyNodeModal'
import { HostInitModal } from './components/HostInitModal'
import { LogDrawer } from './components/LogDrawer'
import { QuickDeployModal } from './components/QuickDeployModal'
import { DeploymentsPage } from './pages/DeploymentsPage'
import { HostsPage } from './pages/HostsPage'
import { InitScriptsPage } from './pages/InitScriptsPage'
import { OverviewPage } from './pages/OverviewPage'
import { ProjectsPage } from './pages/ProjectsPage'

// Code-split heavy optional chunks (xterm terminal, Caddy editor, Cloudflare page)
const TerminalModal = lazy(() => import('./components/TerminalModal'))
const CaddyModal = lazy(() => import('./components/CaddyModal').then((m) => ({ default: m.CaddyModal })))
const CloudflarePage = lazy(() => import('./pages/CloudflarePage').then((m) => ({ default: m.CloudflarePage })))

export type DeployTab = 'overview' | 'hosts' | 'projects' | 'deployments' | 'init' | 'cloudflare'
const VALID_TABS: readonly DeployTab[] = ['overview', 'hosts', 'projects', 'deployments', 'init', 'cloudflare']

/** "Remote deploy" module: everything dashbord did before modules existed. */
export function DeployModule({ active }: { active: boolean }) {
  const shell = useShell()
  const { notify, confirm, setModule, refreshAuth } = shell

  const [tab, setTabState] = useState<DeployTab>(() => initialTab('deploy', VALID_TABS, 'overview'))
  const setTab = useCallback(
    (next: DeployTab) => {
      setTabState(next)
      writeHash('deploy', next)
    },
    [],
  )
  useEffect(() => {
    if (!active) return
    // Becoming active through a link / hash edit: follow the tab it names instead of overwriting it.
    const h = readHash()
    if (h.module === 'deploy' && h.tab !== tab && VALID_TABS.includes(h.tab as DeployTab)) {
      setTabState(h.tab as DeployTab)
      return
    }
    writeHash('deploy', tab)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, tab])
  useEffect(() => {
    const onHash = () => {
      const h = readHash()
      if (h.module === 'deploy' && VALID_TABS.includes(h.tab as DeployTab)) setTabState(h.tab as DeployTab)
    }
    window.addEventListener('hashchange', onHash)
    return () => window.removeEventListener('hashchange', onHash)
  }, [])

  // Core data
  const [overview, setOverview] = useState<OverviewData | null>(null)
  const [projects, setProjects] = useState<Project[]>([])
  const [initTasks, setInitTasks] = useState<InitTask[]>([])
  const [deployTasks, setDeployTasks] = useState<DeployTask[]>([])
  const [cfConfig, setCFConfig] = useState<CloudflareConfig | null>(null)
  const prevRunningInitRef = useRef<Set<string>>(new Set())
  const prevRunningDeployRef = useRef<Set<string>>(new Set())

  // Modules / drawers
  const [quickDeployOpen, setQuickDeployOpen] = useState(false)
  const [terminalHost, setTerminalHost] = useState<Host | null>(null)
  const [initHost, setInitHost] = useState<Host | null>(null)
  const [headscaleHost, setHeadscaleHost] = useState<Host | null>(null)
  const [proxyNodeHost, setProxyNodeHost] = useState<Host | null>(null)
  const [deployTarget, setDeployTarget] = useState<{ dep: Deployment; autoStart: boolean } | null>(null)
  const [batchDeployTarget, setBatchDeployTarget] = useState<{ project: Project; instances: Deployment[]; autoStart?: boolean } | null>(null)
  const [envTarget, setEnvTarget] = useState<
    { kind: 'project'; project: Project } | { kind: 'deployment'; deployment: Deployment; project?: Project } | null
  >(null)
  const [logTarget, setLogTarget] = useState<Deployment | null>(null)
  const [caddyTarget, setCaddyTarget] = useState<Deployment | null>(null)

  const refreshCloudflare = useCallback(async () => {
    try {
      setCFConfig(await api<CloudflareConfig>('/api/cloudflare/config'))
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
        setBatchDeployTarget({ project: proj, instances: allDeps.filter((d) => d.project_id === proj.id), autoStart: false })
      }
    } else if (task.deployment_id) {
      const dep = allDeps.find((d) => d.id === task.deployment_id)
      if (dep) setDeployTarget({ dep, autoStart: false })
    }
  }

  const inspectAll = useCallback(async () => {
    notify('正在执行全量巡检...')
    await api('/api/inspect-all', { method: 'POST' }).catch((e) => notify(e.message, true))
    refreshAll()
    notify('全量巡检已完成')
  }, [notify, refreshAll])

  // ---------- ⌘K commands ----------
  const hosts = overview?.hosts
  const deployments = overview?.deployments
  const commands = useMemo<CommandItem[]>(() => {
    const projMap = new Map(projects.map((p) => [p.id, p]))
    const go = (t: DeployTab) => () => {
      setModule('deploy')
      setTab(t)
    }
    const all: CommandItem[] = [
      { id: 'act-quick-deploy', module: 'deploy', category: '快捷操作', title: '一键快速部署新服务', sub: '自动识别目录 / Docker 并绑定机器发布', icon: Zap, run: () => setQuickDeployOpen(true) },
      { id: 'act-inspect', module: 'deploy', category: '快捷操作', title: '全量巡检全部机器与服务状态', sub: '立即探测 SSH、资源占用与容器/systemd 存活', icon: RefreshCw, run: inspectAll },
      { id: 'nav-overview', module: 'deploy', category: '页面跳转', title: '前往：巡检与恢复大盘', icon: LayoutDashboard, run: go('overview') },
      { id: 'nav-hosts', module: 'deploy', category: '页面跳转', title: '前往：机器管理', icon: Server, run: go('hosts') },
      { id: 'nav-projects', module: 'deploy', category: '页面跳转', title: '前往：服务与产物库', icon: LayoutDashboard, run: go('projects') },
      { id: 'nav-deployments', module: 'deploy', category: '页面跳转', title: '前往：部署实例矩阵', icon: LayoutDashboard, run: go('deployments') },
      { id: 'nav-init', module: 'deploy', category: '页面跳转', title: '前往：新机初始化脚本', icon: LayoutDashboard, run: go('init') },
      { id: 'nav-cf', module: 'deploy', category: '页面跳转', title: '前往：Cloudflare DNS', icon: Globe, run: go('cloudflare') },
    ]
    for (const h of hosts || []) {
      all.push({
        id: `ssh-${h.id}`,
        module: 'deploy',
        category: 'Web SSH 终端',
        title: `打开终端 · ${h.name}`,
        sub: `${h.username}@${h.host}:${h.port}${h.jump_host_name ? ` (跳板: ${h.jump_host_name})` : ''}`,
        icon: Terminal,
        run: () => setTerminalHost(h),
      })
    }
    for (const d of deployments || []) {
      const instLabel = `${d.project_name} @ ${d.host_name}${d.instance_name ? ` (${d.instance_name})` : ''}`
      all.push(
        { id: `dep-run-${d.id}`, module: 'deploy', category: '实例发版', title: `一键发版 · ${instLabel}`, sub: `${d.process_mode} · ${d.remote_dir}`, icon: Zap, run: () => openDeploy(d, true) },
        { id: `dep-log-${d.id}`, module: 'deploy', category: '实例日志', title: `查看实时日志 · ${instLabel}`, sub: d.service_name, icon: ScrollText, run: () => setLogTarget(d) },
        { id: `dep-env-${d.id}`, module: 'deploy', category: '环境变量', title: `编辑环境变量 · ${instLabel}`, sub: '支持一键保存并同步重启', icon: KeyRound, run: () => setEnvTarget({ kind: 'deployment', deployment: d, project: projMap.get(d.project_id) }) },
        { id: `dep-caddy-${d.id}`, module: 'deploy', category: 'Caddy 站点', title: `Caddy 反代编排 · ${instLabel}`, sub: d.caddy_config?.listen_addr || '未启用', icon: Globe, run: () => setCaddyTarget(d) },
      )
    }
    return all
  }, [deployments, hosts, inspectAll, openDeploy, projects, setModule, setTab])
  useRegisterCommands('deploy', commands)

  if (!active) {
    // Stay mounted (keeps state + palette commands), render nothing.
    return null
  }

  const navItems: NavItem<DeployTab>[] = [
    { id: 'overview', label: '巡检与恢复大盘', icon: LayoutDashboard, badge: overview?.stopped_deps || 0, alert: true },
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
    <>
      <ShellLayout
        actions={
          <button
            onClick={() => setQuickDeployOpen(true)}
            title="一键快速部署新服务"
            className="flex h-9 w-full items-center justify-center gap-2 whitespace-nowrap rounded-xl bg-gradient-to-r from-indigo-600 to-violet-600 px-2.5 text-xs font-semibold text-white shadow-md shadow-indigo-600/20 transition hover:from-indigo-500 hover:to-violet-500"
          >
            <Zap className="h-3.5 w-3.5 shrink-0" />
            {!shell.sidebarCollapsed && <span>一键快速部署新服务</span>}
          </button>
        }
        nav={<SidebarNav items={navItems} active={tab} onSelect={setTab} />}
        sidebarExtra={
          !shell.sidebarCollapsed && (runningDeployCount > 0 || runningInitCount > 0) ? (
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
          ) : null
        }
        footer={
          <PanelSettingsFooter
            label="无 Agent · 直连 / 跳板隧道"
            extra={
              shell.authStatus?.auto_inspect_minutes ? (
                <span className="shrink-0 rounded bg-cyan-500/15 px-1 font-mono text-[9px] text-cyan-300">
                  {shell.authStatus.auto_inspect_minutes}m巡检
                </span>
              ) : null
            }
          />
        }
      >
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
            onOpenHeadscale={setHeadscaleHost}
            onOpenProxyNode={setProxyNodeHost}
            onRequestConfirm={confirm}
            onNotify={notify}
          />
        )}
        {tab === 'projects' && (
          <ProjectsPage
            projects={projects}
            deployments={overview?.deployments || []}
            onRefresh={refreshAll}
            onOpenEnv={(p) => setEnvTarget({ kind: 'project', project: p })}
            onRequestConfirm={confirm}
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
          <Suspense fallback={<div className="py-12 text-center text-xs text-slate-500">加载中...</div>}>
            <CloudflarePage
              hosts={overview?.hosts || []}
              cfConfig={cfConfig}
              onConfigUpdated={refreshCloudflare}
              onRequestConfirm={confirm}
              onNotify={notify}
            />
          </Suspense>
        )}
      </ShellLayout>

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

      <HostInitModal host={initHost} tasks={initTasks} onTasksChange={refreshInitTasks} onClose={() => setInitHost(null)} onDone={refreshAll} />
      <HeadscaleModal
        host={headscaleHost}
        tasks={initTasks}
        cfConfig={cfConfig}
        onTasksChange={refreshInitTasks}
        onClose={() => setHeadscaleHost(null)}
        onDone={refreshAll}
      />
      <ProxyNodeModal
        host={proxyNodeHost}
        tasks={initTasks}
        onTasksChange={refreshInitTasks}
        onClose={() => setProxyNodeHost(null)}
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

      <EnvQuickModal target={envTarget} onClose={() => setEnvTarget(null)} onSaved={refreshAll} onNotify={notify} />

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
    </>
  )
}
