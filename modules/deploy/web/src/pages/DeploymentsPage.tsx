/** 部署实例页负责实例操作和历史查询。 */
import { recoveryRows } from '../releaseRecovery'
import type { InspectionView } from '../inspection'
import { ProjectHealth } from '../components/ProjectHealth'
import { DeploymentEnvironments } from '../components/DeploymentEnvironments'
import { environmentLabel } from '../environments'
import { confirmDeploymentVersion, deploymentPendingNotice } from '../deploymentVersion'
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import {
  Cloud,
  Container,
  CopyPlus,
  Edit2,
  ExternalLink,
  FileCode2,
  Globe,
  HardDrive,
  History,
  KeyRound,
  Layers,
  Loader2,
  Play,
  Plus,
  RefreshCw,
  Rocket,
  RotateCw,
  ScrollText,
  Search,
  Square,
  SquareTerminal,
  Trash2,
  X,
  Zap,
} from 'lucide-react'
import { api, formatTime, getCaddyFileKey, getCaddyLiveUrl } from '../runtime'
import type { ConfirmState } from '../runtime'
import { defaultDockerConfig, DockerConfigFields } from '../components/DockerConfigFields'
import { SharedPathsEditor, normalizeSharedDirs, normalizeSharedPaths } from '../components/SharedDirsEditor'
import { EnvVarsEditor } from '../runtime'
import { useEscape } from '../runtime'
import { useFormGuard } from '../runtime'
import { CAP, useCapability, useHostLabel } from '../runtime'
import { openLink } from '../runtime'
import { InspectionBadges, StatusBadge } from './OverviewPage'
import { isLocalHost, LOCAL_HOST_ID, type CaddyConfig, type CloudflareConfig, type CloudflareUpsertResult, type Deployment, type Host, type Project, type Release } from '../runtime'
import { Card, EmptyState, PageHeader, Pill, RowMenu, SearchField, Segmented, StatusDot, Tag, Toolbar } from '../runtime'
import { ModalShell } from '../runtime'

interface Props {
  deployments: Deployment[]
  inspections?: ReadonlyMap<string, InspectionView>
  projects: Project[]
  hosts: Host[]
  cfConfig?: CloudflareConfig | null
  onRefresh: () => void
  onOpenDeploy: (d: Deployment, autoStart?: boolean) => void
  onOpenBatchDeploy: (p: Project, instances: Deployment[]) => void
  onOpenEnv: (d: Deployment, p?: Project) => void
  onOpenLogs: (d: Deployment) => void
  onOpenCaddy: (d: Deployment) => void
  onRequestConfirm: (state: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
  /** Instance to scroll to and highlight (from a jump on another page); seq re-triggers. */
  focusId?: string
  focusSeq?: number
  /** Automatically open the create-local-deployment modal when incremented (after clone-for-deploy). */
  autoCreateLocalSeq?: number
  onOpenProject: (projectId: string) => void
  onOpenTerminal: (d: Deployment) => void
  /** Only this project's instances (embedded in the project's 部署 tab). */
  projectId?: string
  /** Show only the instances on this machine (from 机器); seq re-triggers. */
  hostFilter?: { hostId: string; seq: number } | null
  /** Opens a machine on the 机器 page (or 本机服务 for __local__). */
  onOpenHost?: (hostId: string) => void
  /** Opens QuickDeployModal for direct local binary / dist folder deployment. */
  onOpenQuickDeploy?: () => void
}

function defaultLocalDirForSlug(slug?: string): string {
  return `~/.dashbord/apps/${slug || 'app'}`
}

function defaultRemoteDirForSlug(slug?: string): string {
  return `/opt/dashbord/apps/${slug || 'app'}`
}

function defaultStaticCaddyConfig(isLocal: boolean, existing?: Partial<CaddyConfig>): CaddyConfig {
  return {
    mode: existing?.mode || (isLocal ? 'port' : 'domain'),
    listen_addr: existing?.listen_addr ?? (existing?.mode ? '' : isLocal ? ':8080' : ''),
    enable_gzip: existing?.enable_gzip ?? true,
    serve_static: existing?.serve_static ?? true,
    static_root: existing?.static_root || '',
    static_sub: existing?.static_sub || '',
    static_prefix: existing?.static_prefix || '/',
    spa_fallback: existing?.spa_fallback ?? true,
    browse_files: existing?.browse_files ?? false,
    upstreams: existing?.upstreams ? existing.upstreams.map((u) => ({ ...u })) : [],
    max_body_size: existing?.max_body_size || '',
    enable_cors: existing?.enable_cors ?? false,
    enable_access_log: existing?.enable_access_log ?? false,
    basic_auth_user: existing?.basic_auth_user || '',
    basic_auth_pass: existing?.basic_auth_pass || '',
    custom_headers: existing?.custom_headers ? existing.custom_headers.map((h) => ({ ...h })) : [],
    extra_directives: existing?.extra_directives || '',
    use_raw: existing?.use_raw ?? false,
    raw_snippet: existing?.raw_snippet || '',
  }
}

/**
 * 按 Props 中的部署实例、主机、项目和操作回调渲染实例页，返回 JSX.Element。
 * 控制错误由宿主提示。项目暂时不可解析时保留实例供核对，禁止依赖过期项目缓存发版。
 */
export function DeploymentsPage({
  deployments: allDeployments,
  inspections,
  projects,
  hosts,
  cfConfig,
  onRefresh,
  onOpenDeploy,
  onOpenBatchDeploy,
  onOpenEnv,
  onOpenLogs,
  onOpenCaddy,
  onRequestConfirm,
  onNotify,
  focusId,
  focusSeq,
  autoCreateLocalSeq,
  onOpenProject,
  onOpenTerminal,
  projectId,
  hostFilter,
  onOpenHost,
  onOpenQuickDeploy,
}: Props) {
  const scoped = Boolean(projectId)
  const localCap = useCapability(CAP.localServices)
  const { label: localHostLabel } = useHostLabel()
  const canDeployLocal = localCap.available
  const canCreateAny = hosts.length > 0 || canDeployLocal

  const deployments = useMemo(() => (projectId ? allDeployments.filter((d) => d.project_id === projectId) : allDeployments), [allDeployments, projectId])
  const [highlight, setHighlight] = useState<string | null>(null)
  const [viewMode, setViewMode] = useState<'grouped' | 'host' | 'flat'>('grouped')
  const [hostId, setHostId] = useState<string | null>(null)
  const [search, setSearch] = useState('')
  const [statusFilter, setStatusFilter] = useState<'all' | 'running' | 'abnormal' | 'unreleased'>('all')

  const [modalOpen, setModalOpen] = useState(false)
  const [environmentEditor, setEnvironmentEditor] = useState<{ project: string; instance?: Deployment }>()
  // 宿主可以复用同一页面切换项目。切换后卸载旧对话框，避免旧写入回执影响下一项目的草稿。
  useLayoutEffect(() => {
    setEnvironmentEditor(undefined)
  }, [projectId])
  const [editing, setEditing] = useState<Deployment | null>(null)
  const [createMode, setCreateMode] = useState<'single' | 'batch'>('single')
  const [batchHostIds, setBatchHostIds] = useState<string[]>([])
  const [replicasPerHost, setReplicasPerHost] = useState(1)
  const [instancePrefix, setInstancePrefix] = useState('')
  const [form, setForm] = useState<Partial<Deployment>>({})
  const [syncStaticCF, setSyncStaticCF] = useState(false)
  const [staticCFProxied, setStaticCFProxied] = useState(false)
  const [saving, setSaving] = useState(false)
  const [sharedPickerOpen, setSharedPickerOpen] = useState(false)
  const [inspectingAll, setInspectingAll] = useState(false)
  const [checkingId, setCheckingId] = useState<string | null>(null)
  const [busyId, setBusyId] = useState<string | null>(null)
  const control = async (d: Deployment, action: 'start' | 'stop' | 'restart') => {
    const label = { start: '启动', stop: '停止', restart: '重启' }[action]
    setBusyId(d.id)
    try {
      await api(`/api/deployments/${encodeURIComponent(d.id)}/control`, {
        method: 'POST',
        body: JSON.stringify({ action }),
      })
      onNotify(`${d.project_name} @ ${d.host_name} 已执行${label}`)
      onRefresh()
    } catch (e: any) {
      onNotify(e?.message || `执行${label}失败`, true)
    } finally {
      setBusyId(null)
    }
  }

  const inspectAll = async () => {
    if (inspectingAll) return
    setInspectingAll(true)
    try {
      await api('/api/inspect-all', { method: 'POST' })
      onNotify('已完成全部机器与部署实例状态巡检')
      onRefresh()
    } catch (e: any) {
      onNotify('状态巡检未完成：' + (e?.message || '请核对主机连接'), true)
    } finally {
      setInspectingAll(false)
    }
  }

  const checkOne = async (d: Deployment) => {
    if (checkingId) return
    setCheckingId(d.id)
    try {
      if (isLocalHost(d.host_id) || d.route_key) {
        await api(`/api/deployments/${encodeURIComponent(d.id)}/inspect-health`, {
          method: 'POST',
          body: JSON.stringify({
            project_id: d.project_id,
            host_id: d.host_id,
            route_key: d.route_key,
            updated_at: d.updated_at,
          }),
        })
      } else {
        await api(`/api/deployments/${encodeURIComponent(d.id)}/check`, { method: 'POST' })
      }
      onNotify(`已检查 ${d.project_name}${d.instance_name ? ` (${d.instance_name})` : ''} 的运行状态`)
      onRefresh()
    } catch (e: any) {
      onNotify('检查运行状态失败：' + (e?.message || '请核对实例版本与主机连接'), true)
    } finally {
      setCheckingId(null)
    }
  }
  const [historyDep, setHistoryDep] = useState<Deployment | null>(null)
  const [releases, setReleases] = useState<Release[]>([])
  const [historyState, setHistoryState] = useState<'loading' | 'ready' | 'failed'>('loading')
  const historyRequest = useRef(0)

  const depForm = useFormGuard(modalOpen, () => setModalOpen(false), modalOpen && !saving && !sharedPickerOpen)
  useEscape(Boolean(historyDep), () => setHistoryDep(null))

  // 外部导航和项目巡检共用定位逻辑。每次选中都生成独立请求，重复定位同一实例也会清除旧筛选并重新滚动。
  const [location, setLocation] = useState<{ id: string }>()
  const focusedRow = useRef<HTMLTableRowElement>(null)
  // 项目插槽与全局列表可能同时挂载。只关注本页的数据和行引用，等待异步清单到达后再滚动。
  const locationReady = !!location && deployments.some(d => d.id === location.id)
  /** 接收 id（实例标识），无返回值和错误。只切换当前列表的可见范围，不加载其他项目。 */
  function locate(id: string) {
    setLocation({ id })
  }
  useEffect(() => {
    if (focusId) locate(focusId)
  }, [focusId, focusSeq])
  useEffect(() => {
    if (!location || !locationReady) return
    setHostId(null)
    setSearch('')
    setStatusFilter('all')
    setHighlight(location.id)
  }, [location, locationReady])
  // 等筛选清空并提交行引用后再移动焦点。即使重复定位同一行，筛选变化也要触发一次重新定位。
  useEffect(() => {
    if (!locationReady || !location || highlight !== location.id || hostId || search || statusFilter !== 'all' || !focusedRow.current) return
    focusedRow.current.focus({ preventScroll: true })
    focusedRow.current.scrollIntoView({ behavior: 'smooth', block: 'center' })
    // 定位成功后消费请求，避免用户修改筛选或刷新列表时，旧请求再次抢占焦点。
    setLocation(undefined)
  }, [location, locationReady, highlight, hostId, search, statusFilter])
  // 高亮独立于定位请求，在列表变化或重新筛选后仍按时撤销。卸载时取消定时器。
  useEffect(() => {
    if (!highlight) return
    const timer = setTimeout(() => setHighlight(null), 2500)
    return () => clearTimeout(timer)
  }, [highlight, location])

  // 从主机页跳入时，优先显示该主机的实例，丢弃仍在等待数据的旧定位请求。
  useEffect(() => {
    if (!hostFilter) return
    setLocation(undefined)
    setHostId(hostFilter.hostId)
    setSearch('')
    setStatusFilter('all')
  }, [hostFilter])
  const filterHostName = hostId ? (isLocalHost(hostId) ? localHostLabel : hosts.find((h) => h.id === hostId)?.name) : undefined

  /** 根据 d（Deployment，实例）和 className（string，样式）返回机器链接或失效提示，无异常。 */
  const hostLink = (d: Deployment, className: string) =>
    onOpenHost && !d.host_missing ? (
      <button
        type="button"
        onClick={() => onOpenHost(d.host_id)}
        title={isLocalHost(d.host_id) ? '在「项目 · 本机」中查看' : '在「机器」中查看'}
        className={`${className} text-left hover:text-primary hover:underline`}
      >
        {d.host_name}
      </button>
    ) : (
      <span className={className}>{d.host_name}</span>
    )

  const projectLink = (pid: string, children: React.ReactNode, className = 'font-medium text-ink') => (
    <button type="button" onClick={() => onOpenProject(pid)} title="打开项目的部署页" className={`${className} text-left hover:text-primary hover:underline`}>
      {children}
    </button>
  )

  const projectById = useMemo(() => {
    const m = new Map<string, Project>()
    for (const p of projects) m.set(p.id, p)
    return m
  }, [projects])

  /** 无参数，返回当前机器目录中不能完整连接的目标标识集合，不访问网络，无异常。 */
  const brokenJumps = useMemo(() => new Set(hosts.filter((h) => h.jump_unavailable).map((h) => h.id)), [hosts])

  /** 接收 d（Deployment，实例），返回是否需要先恢复机器或跳板，无异常。 */
  const needsHostRepair = (d: Deployment) => !!d.host_missing || brokenJumps.has(d.host_id)

  /** 接收 d（实例），返回有效巡检状态，缺失时显示未知，无异常。独立旧入口没有监控投影时保留原列表的状态。 */
  const runtimeStatus = (d: Deployment) => inspections ? inspections.get(d.id)?.status || 'unknown' : d.runtime_status
  const filteredDeployments = useMemo(() => {
    const q = search.trim().toLowerCase()
    return deployments.filter((d) => {
      if (hostId && d.host_id !== hostId) return false
      const view = inspections?.get(d.id)
      const status = inspections ? view?.status : d.runtime_status
      if (statusFilter === 'running' && status !== 'running') return false
      if (statusFilter === 'abnormal' && !view?.problem && !d.host_missing && !brokenJumps.has(d.host_id) && status !== 'stopped' && status !== 'failed') return false
      if (statusFilter === 'unreleased' && d.current_release) return false
      if (!q) return true
      return (
        (d.project_name || '').toLowerCase().includes(q) ||
        d.host_id.toLowerCase().includes(q) ||
        (d.host_name || '').toLowerCase().includes(q) ||
        (d.host_address || '').toLowerCase().includes(q) ||
        environmentLabel(d).toLowerCase().includes(q) ||
        (d.instance_name || '').toLowerCase().includes(q) ||
        d.service_name.toLowerCase().includes(q) ||
        (d.caddy_config?.listen_addr || '').toLowerCase().includes(q)
      )
    })
  }, [deployments, search, statusFilter, hostId, brokenJumps, inspections])

  const groupedByProject = useMemo(() => {
    const map = new Map<string, { project?: Project; projectName: string; items: Deployment[] }>()
    for (const d of filteredDeployments) {
      const existing = map.get(d.project_id)
      if (existing) {
        existing.items.push(d)
      } else {
        map.set(d.project_id, {
          project: d.project_slug ? projectById.get(d.project_id) : undefined,
          projectName: d.project_name || '未知服务',
          items: [d],
        })
      }
    }
    return Array.from(map.values())
  }, [filteredDeployments, projectById])

  const groupedByHost = useMemo(() => {
    const map = new Map<string, { hostId: string; host?: Host; hostName: string; hostAddr?: string; isLocal: boolean; items: Deployment[] }>()
    for (const d of filteredDeployments) {
      const g = map.get(d.host_id)
      if (g) g.items.push(d)
      else {
        const local = isLocalHost(d.host_id)
        const h = local ? undefined : hosts.find((x) => x.id === d.host_id)
        map.set(d.host_id, {
          hostId: d.host_id,
          host: h,
          hostName: d.host_name || (local ? localHostLabel : '未知机器'),
          hostAddr: local ? '127.0.0.1' : h?.host || d.host_address,
          isLocal: local,
          items: [d],
        })
      }
    }
    return Array.from(map.values()).sort((a, b) => {
      if (a.isLocal !== b.isLocal) return a.isLocal ? -1 : 1
      return a.hostName.localeCompare(b.hostName)
    })
  }, [filteredDeployments, hosts, localHostLabel])

  const defaultModeForTarget = (p?: Project, targetHostId?: string): Deployment['process_mode'] => {
    const local = isLocalHost(targetHostId)
    if (!p) return local ? 'process' : 'systemd'
    if (p.service_type === 'frontend') return 'static'
    if (p.service_type === 'docker') return 'docker'
    if (p.service_type === 'legacy') return 'legacy'
    return local ? 'process' : 'systemd'
  }

  const defaultDirForTarget = (p?: Project, targetHostId?: string): string => {
    const slug = p?.slug || 'app'
    if (isLocalHost(targetHostId)) {
      if (!p?.default_remote_dir || p.default_remote_dir === defaultRemoteDirForSlug(slug)) {
        return defaultLocalDirForSlug(slug)
      }
      return p.default_remote_dir
    }
    return p?.default_remote_dir || defaultRemoteDirForSlug(slug)
  }

  const openCreate = (preselectProjectId?: string, initialCreateMode: 'single' | 'batch' = 'single', preferLocal = false) => {
    const p = (preselectProjectId ? projectById.get(preselectProjectId) : undefined) || projects[0]
    const useLocalFirst = canDeployLocal && (preferLocal || hosts.length === 0)
    const h = useLocalFirst ? undefined : hosts.find((item) => !item.jump_unavailable)
    // 远端目录仍有机器但均不可用时，不能自动把部署切换到本机。
    const initialHostId = useLocalFirst ? LOCAL_HOST_ID : h?.id || ''
    setEditing(null)
    setCreateMode(initialCreateMode)
    setBatchHostIds(initialHostId ? [initialHostId] : [])
    setReplicasPerHost(1)
    setInstancePrefix('')
    setSyncStaticCF(false)
    setStaticCFProxied(Boolean(cfConfig?.default_proxied))
    setForm({
      project_id: p?.id || '',
      host_id: initialHostId,
      instance_name: '',
      remote_dir: defaultDirForTarget(p, initialHostId),
      process_mode: defaultModeForTarget(p, initialHostId),
      service_name: p ? `dashbord-${p.slug}` : '',
      exec_start: p?.default_exec_start || '',
      run_user: h?.username || (isLocalHost(initialHostId) ? '' : 'ubuntu'),
      auto_start: true,
      env_vars: [],
      config_files: [],
      shared_dirs: [],
      shared_paths: [],
      docker_config: p?.default_docker_config ? { ...defaultDockerConfig(), ...p.default_docker_config } : defaultDockerConfig(),
      legacy_check_cmd: '',
      legacy_start_cmd: '',
      legacy_stop_cmd: '',
      legacy_log_path: '',
      health_check_type: 'none',
      health_check_target: '',
      health_check_timeout: 15,
      caddy_enabled: p?.service_type === 'frontend',
      caddy_config: defaultStaticCaddyConfig(isLocalHost(initialHostId)),
    })
    setModalOpen(true)
  }

  const lastAutoCreateRef = useRef(0)
  useEffect(() => {
    const seq = autoCreateLocalSeq || 0
    if (seq <= lastAutoCreateRef.current || !canDeployLocal) return
    if (projectId && !projectById.has(projectId)) return
    lastAutoCreateRef.current = seq
    openCreate(projectId, 'single', true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [autoCreateLocalSeq, canDeployLocal, projectId, projectById])

  const openClone = (src: Deployment) => {
    const p = projectById.get(src.project_id)
    const slug = src.project_slug || p?.slug || 'app'
    const baseDir = isLocalHost(src.host_id)
      ? defaultDirForTarget(p, src.host_id)
      : p?.default_remote_dir || defaultRemoteDirForSlug(slug)
    const nextInst = src.instance_name ? `${src.instance_name}-copy` : 'node-2'
    setEditing(null)
    setCreateMode('single')
    setSyncStaticCF(false)
    setStaticCFProxied(Boolean(cfConfig?.default_proxied))
    setForm({
      ...src,
      id: undefined,
      local_service_id: undefined,
      instance_name: nextInst,
      remote_dir: `${baseDir}-${nextInst}`,
      service_name: `dashbord-${slug}-${nextInst}`,
      docker_config: {
        ...defaultDockerConfig(),
        ...(src.docker_config || {}),
        container_name: '',
      },
      env_vars: (src.env_vars || []).map((kv) => ({ ...kv })),
      config_files: (src.config_files || []).map((cf) => ({ ...cf })),
      shared_dirs: normalizeSharedDirs(src.shared_dirs || []),
      shared_paths: normalizeSharedPaths(src.shared_paths || [], src.shared_dirs),
      caddy_enabled: false,
      caddy_config: defaultStaticCaddyConfig(isLocalHost(src.host_id), src.caddy_config),
    })
    setModalOpen(true)
    onNotify('已克隆实例配置，请确认目标位置、实例标识或监听端口后保存')
  }

  const openEdit = (d: Deployment) => {
    setEditing(d)
    setCreateMode('single')
    setSyncStaticCF(false)
    setStaticCFProxied(Boolean(cfConfig?.default_proxied))
    setForm({
      ...d,
      shared_dirs: normalizeSharedDirs(d.shared_dirs || []),
      shared_paths: normalizeSharedPaths(d.shared_paths || [], d.shared_dirs),
      docker_config: { ...defaultDockerConfig(), ...(d.docker_config || {}) },
      caddy_config: defaultStaticCaddyConfig(isLocalHost(d.host_id), d.caddy_config),
    })
    setModalOpen(true)
  }

  const onSelectProject = (nextProjectId: string) => {
    const p = projects.find((x) => x.id === nextProjectId)
    setForm((prev) => {
      const targetId = createMode === 'single' ? prev.host_id : batchHostIds.length === 1 ? batchHostIds[0] : ''
      const nextMode = defaultModeForTarget(p, targetId)
      return {
        ...prev,
        project_id: nextProjectId,
        remote_dir: defaultDirForTarget(p, targetId) || prev.remote_dir,
        service_name: p ? `dashbord-${p.slug}` : prev.service_name,
        exec_start: p?.default_exec_start || prev.exec_start,
        process_mode: nextMode,
        docker_config: p?.default_docker_config ? { ...defaultDockerConfig(), ...p.default_docker_config } : defaultDockerConfig(),
        caddy_enabled: p?.service_type === 'frontend',
        caddy_config: defaultStaticCaddyConfig(isLocalHost(targetId), prev.caddy_config),
      }
    })
  }

  const onSelectHost = (nextHostId: string) => {
    const h = hosts.find((x) => x.id === nextHostId)
    setForm((prev) => {
      const p = prev.project_id ? projectById.get(prev.project_id) : undefined
      const slug = p?.slug || 'app'
      const wasLocal = isLocalHost(prev.host_id)
      const nowLocal = isLocalHost(nextHostId)
      let nextDir = prev.remote_dir || ''
      if (wasLocal !== nowLocal) {
        if (!nextDir || nextDir === defaultRemoteDirForSlug(slug) || nextDir === defaultLocalDirForSlug(slug) || nextDir === p?.default_remote_dir) {
          nextDir = defaultDirForTarget(p, nextHostId)
        }
      }
      let nextMode = prev.process_mode
      if (nowLocal && prev.process_mode === 'systemd' && (!p || p.service_type === 'binary' || p.service_type === 'script')) {
        nextMode = 'process'
      } else if (!nowLocal && prev.process_mode === 'process') {
        nextMode = 'systemd'
      }
      let nextCaddy = prev.caddy_config || defaultStaticCaddyConfig(nowLocal)
      if (wasLocal !== nowLocal && !nextCaddy.use_raw) {
        if (nowLocal && nextCaddy.mode === 'domain' && !nextCaddy.listen_addr.trim()) {
          nextCaddy = { ...nextCaddy, mode: 'port', listen_addr: ':8080' }
        } else if (!nowLocal && nextCaddy.mode === 'port' && nextCaddy.listen_addr.trim() === ':8080') {
          nextCaddy = { ...nextCaddy, mode: 'domain', listen_addr: '' }
        }
      }
      return {
        ...prev,
        host_id: nextHostId,
        remote_dir: nextDir,
        process_mode: nextMode,
        run_user: nowLocal ? '' : h?.username || prev.run_user || 'ubuntu',
        caddy_config: nextCaddy,
      }
    })
  }

  const toggleBatchHost = (targetHostId: string) => {
    setBatchHostIds((prev) => {
      const next = prev.includes(targetHostId) ? prev.filter((x) => x !== targetHostId) : [...prev, targetHostId]
      const onlyLocal = next.length > 0 && next.every(isLocalHost)
      setForm((cur) => {
        const p = cur.project_id ? projectById.get(cur.project_id) : undefined
        const slug = p?.slug || 'app'
        let nextMode = cur.process_mode
        if (!onlyLocal && cur.process_mode === 'process') nextMode = 'systemd'
        else if (onlyLocal && cur.process_mode === 'systemd' && (!p || p.service_type === 'binary' || p.service_type === 'script')) nextMode = 'process'
        let nextDir = cur.remote_dir || ''
        if (onlyLocal && (!nextDir || nextDir === defaultRemoteDirForSlug(slug))) nextDir = defaultLocalDirForSlug(slug)
        else if (!onlyLocal && nextDir === defaultLocalDirForSlug(slug)) nextDir = p?.default_remote_dir || defaultRemoteDirForSlug(slug)
        return { ...cur, process_mode: nextMode, remote_dir: nextDir }
      })
      return next
    })
  }

  /** 接收 e（React.FormEvent，表单提交事件），返回 Promise<void>。在域名同步等副作用前阻止失效目标，写入失败由页面提示。 */
  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    const targets = editing ? [editing.host_id] : createMode === 'batch' ? batchHostIds : [form.host_id]
    if (!targets.length || targets.some((id) => !id || (!isLocalHost(id) && !hosts.some((h) => h.id === id && !h.jump_unavailable)))) {
      onNotify('机器或跳板不可用，请先恢复原机器或修复跳板配置', true)
      return
    }
    if (form.process_mode === 'static' && form.caddy_enabled && !form.caddy_config?.use_raw) {
      const cm = form.caddy_config?.mode || 'domain'
      const addr = (form.caddy_config?.listen_addr || '').trim()
      if ((cm === 'domain' || cm === 'domain_http' || cm === 'domain_custom_https') && !addr) {
        onNotify('已启用 Caddy 静态托管且选择域名模式，请填写监听域名（或切换为纯端口模式，或关闭 Caddy 仅同步文件）', true)
        return
      }
    }
    setSaving(true)
    try {
      if (form.process_mode === 'static' && form.caddy_enabled && !form.caddy_config?.use_raw && syncStaticCF && cfConfig?.configured) {
        const cm = form.caddy_config?.mode || 'domain'
        const isDomainMode = cm === 'domain' || cm === 'domain_http' || cm === 'domain_custom_https'
        const cleanDomain = (form.caddy_config?.listen_addr || '')
          .trim()
          .replace(/^https?:\/\//i, '')
          .replace(/\/.*$/, '')
          .replace(/:\d+$/, '')
        const cfHostId = editing
          ? editing.host_id
          : createMode === 'single'
            ? form.host_id
            : batchHostIds.find((id) => !isLocalHost(id))
        if (isDomainMode && cleanDomain && cfHostId && !isLocalHost(cfHostId)) {
          // DNS 是独立外部操作。旧表单不能先更新域名，随后才发现实例已经改绑。
          if (editing) await confirmDeploymentVersion(editing)
          const pName = (form.project_id ? projectById.get(form.project_id)?.name : editing?.project_name) || 'StaticSite'
          const dnsRes = await api<CloudflareUpsertResult>('/api/cloudflare/records/upsert', {
            method: 'POST',
            body: JSON.stringify({
              domain: cleanDomain,
              host_id: cfHostId,
              use_jump_ip: true,
              proxied: staticCFProxied,
              comment: `Dashbord Static (${pName})`,
            }),
          })
          onNotify(`Cloudflare DNS ${dnsRes.action === 'created' ? '已新建' : '已更新'}: ${dnsRes.record.name} → ${dnsRes.record.content}`)
        }
      }

      if (editing) {
        const saved = await api<Deployment>(`/api/deployments/${editing.id}`, {
          method: 'PUT',
          body: JSON.stringify({ ...form, updated_at: editing.updated_at }),
        })
        onNotify(saved.sync_pending ? deploymentPendingNotice : '配置草稿已保存，可在「发版 → 配置与历史」对照并预览发布', !!saved.sync_pending)
      } else if (createMode === 'batch') {
        if (batchHostIds.length === 0) {
          onNotify('请至少选择一个部署目标（本机或远程机器）', true)
          setSaving(false)
          return
        }
        const created = await api<Deployment[]>('/api/deployments/batch', {
          method: 'POST',
          body: JSON.stringify({
            project_id: form.project_id,
            host_ids: batchHostIds,
            replicas_per_host: replicasPerHost,
            instance_prefix: instancePrefix.trim(),
            template: form,
          }),
        })
        // 已提交的创建不能再次提交，只统计服务端回执标记的待办数量。
        let pending = 0
        for (const instance of created) {
          if (instance.sync_pending) pending++
        }
        onNotify(pending
          ? `已创建 ${created.length} 个实例，其中 ${pending} 个待同步登记。请检查存储后重启补登。`
          : `已批量创建 ${created.length} 个部署实例，可使用「批量发版」核对计划！`, pending > 0)
      } else {
        const saved = await api<Deployment>('/api/deployments', { method: 'POST', body: JSON.stringify(form) })
        onNotify(saved.sync_pending ? deploymentPendingNotice : '已创建部署实例，现在可点击「发版」预览计划', !!saved.sync_pending)
      }
      setModalOpen(false)
      onRefresh()
    } catch (err: any) {
      // 批量请求中断时可能只撤回了部分实例。保留表单供核对，同时重新加载列表，避免重复创建。
      onRefresh()
      onNotify(err.message, true)
    } finally {
      setSaving(false)
    }
  }

  /** 接收 d（Deployment，待核对实例），返回 Promise<void>。区分读取失败与空记录，阻止前一实例的迟到响应覆盖当前历史。 */
  const openHistory = async (d: Deployment) => {
    const request = ++historyRequest.current
    setHistoryDep(d)
    setReleases([])
    setHistoryState('loading')
    try {
      const list = await api<Release[]>(`/api/deployments/${d.id}/releases`)
      if (request !== historyRequest.current) return
      setReleases(list ?? [])
      setHistoryState('ready')
    } catch {
      if (request === historyRequest.current) setHistoryState('failed')
    }
  }

  /** 接收 d（Deployment，确认页的实例快照），无返回值。失败后刷新现场，禁止凭旧确认自动重试清理。 */
  const remove = (d: Deployment) => {
    const instSuffix = d.instance_name ? ` (${d.instance_name})` : ''
    const localTarget = isLocalHost(d.host_id)
    const targetWord = localTarget ? '本机' : '远端'
    const options = []
    if (d.process_mode !== 'static') {
      options.push({
        id: 'cleanup_service',
        label:
          d.process_mode === 'process'
            ? `同时停止并从「本机服务」移除托管进程 (${d.service_name || d.project_name})`
            : d.process_mode === 'docker'
              ? `同时停止并移除${targetWord} Docker 容器 / Compose (${d.service_name})`
              : `同时停止并卸载${targetWord}系统服务 systemd / launchd (${d.service_name})`,
        defaultChecked: Boolean(d.current_release || d.runtime_status === 'running'),
      })
    }
    if (d.caddy_enabled) {
      options.push({
        id: 'cleanup_caddy',
        label: `同时移除${targetWord} Caddy 站点配置 (/etc/caddy/conf.d/${getCaddyFileKey(d)}.caddy)`,
        defaultChecked: true,
      })
    }
    options.push({
      id: 'cleanup_files',
      label: `彻底删除${targetWord}部署目录 (${d.remote_dir})`,
      hint: localTarget
        ? '危险操作：默认不勾选；仅清理该实例独立的发布目录，绝不会触碰项目源码目录 local_dir'
        : '危险操作：默认不勾选，勾选后将清理该实例远端代码与 shared 配置',
      defaultChecked: false,
      danger: true,
    })

    onRequestConfirm({
      title: `解绑并清理部署实例 · ${d.project_name}${instSuffix}`,
      description: `移除此实例会删除本机发布历史。请核对「${d.host_name} (${d.host_address})」及清理范围。取消全部勾选可保留${targetWord}资源。`,
      options,
      confirmLabel: '确认移除',
      danger: true,
      scene: 'deploy',
      /** 接收 checked（Record<string, boolean>，已选清理范围），返回 Promise<void>。登记中断与实际删除失败分别提示。 */
      onConfirm: async (checked) => {
        const qs = new URLSearchParams({
          expected_updated_at: d.updated_at,
          expected_host_id: d.host_id,
          expected_project_id: d.project_id,
        })
        if (checked.cleanup_service) qs.set('cleanup_service', '1')
        if (checked.cleanup_caddy) qs.set('cleanup_caddy', '1')
        if (checked.cleanup_files) qs.set('cleanup_files', '1')
        const cleanup = checked.cleanup_service || checked.cleanup_caddy || checked.cleanup_files
        try {
          const result = await api<{ sync_pending?: boolean }>(`/api/deployments/${d.id}?${qs.toString()}`, { method: 'DELETE' })
          if (result.sync_pending) onNotify('本机已移除实例，同步登记未完成。请检查存储后重启补登，无需再次清理。', true)
          else onNotify('已移除部署实例' + (cleanup ? `并完成${targetWord}清理` : ''))
        } catch (err: any) {
          // 超时可能发生在服务器已执行清理之后，冲突也可能来自其他设备改绑。
          // 先刷新，用户核对后仍可重新打开确认框并取消全部资源清理选项。
          onNotify(err.message || '无法确认删除结果，请刷新核对实例和资源状态', true)
        } finally {
          onRefresh()
        }
      },
    })
  }

  const selectedProjectForForm = form.project_id ? projectById.get(form.project_id) : undefined
  const formTargetIsLocalOnly = editing
    ? isLocalHost(editing.host_id)
    : createMode === 'single'
      ? isLocalHost(form.host_id)
      : batchHostIds.length > 0 && batchHostIds.every(isLocalHost)

  /**
   * 按 d（Deployment）渲染实例行。showProject 和 byHost（boolean）指定项目名和主机的显示方式。
   * 返回 JSX.Element，无异常。缺少服务标识时仅显示上次状态和部署位置，避免向失效引用发送控制指令。
   */
  const renderDeploymentRow = (d: Deployment, showProject: boolean, byHost = false) => {
    const proj = projectById.get(d.project_id)
    const defaultEnvCount = proj?.default_env_vars?.length || 0
    const instanceEnvCount = d.env_vars?.length || 0
    const liveUrl = getCaddyLiveUrl(d)
    const busy = busyId === d.id
    const localTarget = isLocalHost(d.host_id)
    const mode =
      d.process_mode === 'process'
        ? '本机进程'
        : d.process_mode === 'docker'
          ? `docker · ${d.docker_config?.deploy_mode || 'dockerfile'}`
          : d.process_mode
    return (
      <tr key={d.id} id={`dep-${d.id}`} tabIndex={-1} ref={highlight === d.id ? focusedRow : undefined}
        className={highlight === d.id ? '!bg-tone-info-soft transition-colors' : 'transition-colors'}>
        <td className="w-28">
          {inspections ? <InspectionBadges view={inspections.get(d.id)} /> : <StatusBadge status={runtimeStatus(d)} />}
        </td>
        <td>
          {(showProject || byHost) && <div>{d.project_slug ? projectLink(d.project_id, d.project_name) : d.project_name}</div>}
          {!byHost && (
            <div className="flex flex-wrap items-center gap-1.5">
              {hostLink(d, showProject ? 'text-body' : 'font-medium text-ink')}
              <span className="font-mono text-[12px] text-muted">{d.host_address}</span>
              {localTarget && <Tag>免 SSH</Tag>}
            </div>
          )}
          <div className="mt-1 flex flex-wrap items-center gap-1">
            {d.instance_name && (
              <button type="button" disabled={!d.project_slug} onClick={() => onOpenProject(d.project_id)} title={d.project_slug ? '打开项目的部署页' : '项目不可用'}>
                <Tag mono>{d.instance_name}</Tag>
              </button>
            )}
            <button type="button" className="ui-btn h-7 max-w-full text-xs" title="分配部署环境"
              disabled={!proj || !d.project_slug || (localTarget && !canDeployLocal)}
              onClick={() => setEnvironmentEditor({ project: d.project_id, instance: d })}>
              <span className="truncate">{environmentLabel(d)}</span>
            </button>
            <Tag mono={d.process_mode !== 'process'}>
              {d.process_mode === 'docker' && <Container className="h-2.5 w-2.5" />}
              {d.process_mode === 'process' && <HardDrive className="h-2.5 w-2.5" />}
              {mode}
            </Tag>
            {d.auto_start && (d.process_mode === 'systemd' || d.process_mode === 'process') && <Tag>{d.process_mode === 'process' ? '随面板自启' : '开机自启'}</Tag>}
            {d.caddy_enabled &&
              (liveUrl ? (
                <a href={liveUrl} target="_blank" rel="noreferrer" title={`在新标签页访问 ${liveUrl}`} className="inline-flex items-center gap-1 font-mono text-[11px] text-primary hover:underline">
                  {d.caddy_config?.listen_addr || 'Caddy'} <ExternalLink className="h-2.5 w-2.5" />
                </a>
              ) : (
                <Tag mono>Caddy {d.caddy_config?.listen_addr || ''}</Tag>
              ))}
          </div>
        </td>
        <td>
          {d.sync_pending && <div className="mb-0.5 text-[11px] text-tone-warn" title={deploymentPendingNotice}>已保存 · 同步待登记</div>}
          {d.runtime_status === 'unknown' && d.last_status_msg.includes('待核实') && (
            <div className="mb-0.5 text-[11px] text-tone-warn">待核实 · 上次确认</div>
          )}
          <div className="font-mono text-[12px] text-body">{d.current_release || <span className="font-sans text-muted">未发布</span>}</div>
          {d.current_artifact_sha256 && <div className="mt-0.5 font-mono text-[11px] text-muted" title={d.current_artifact_sha256}>
            SHA-256 {d.current_artifact_sha256.slice(0, 12)}
          </div>}
          {d.last_deployed_at && <div className="mt-0.5 text-[11px] text-muted-soft">{formatTime(d.last_deployed_at)}</div>}
        </td>
        <td className="max-w-[240px]">
          <div className="truncate font-mono text-[12px] text-body" title={d.remote_dir}>
            {d.remote_dir}
          </div>
          <div className="truncate font-mono text-[11px] text-muted">{d.service_name}</div>
        </td>
        <td className="whitespace-nowrap text-right font-mono text-[12px] tabular-nums text-muted" title={`实例变量 ${instanceEnvCount}，默认变量 ${defaultEnvCount}，配置文件 ${d.config_files?.length || 0}`}>
          {instanceEnvCount + defaultEnvCount} / {d.config_files?.length || 0}
        </td>
        <td>
          {needsHostRepair(d) || !d.project_slug ? (
            <div className="flex flex-wrap items-center justify-end gap-2 text-xs">
              {d.host_missing ? (
                <div className="max-w-56 break-all text-tone-warn">
                  请从机器同步或备份恢复原机器
                  <div className="select-all font-mono">{d.host_id}</div>
                </div>
              ) : brokenJumps.has(d.host_id) ? (
                <button type="button" disabled={!onOpenHost} className="text-tone-warn hover:underline" onClick={() => onOpenHost?.(d.host_id)}>
                  跳板链不可用 · 查看机器
                </button>
              ) : null}
              {!d.project_slug && <Tag>仅查看 · 请核实项目关联</Tag>}
              <button type="button" className="ui-btn h-8" onClick={() => openHistory(d)}>
                <History className="h-3.5 w-3.5" /> 发布历史
              </button>
            </div>
          ) : (
            <div className="flex items-center justify-end gap-1">
              {d.process_mode !== 'legacy' && (
                <button type="button" onClick={() => onOpenDeploy(d, true)} className="ui-btn ui-btn-primary h-8" title="一键构建并部署">
                  <Zap className="h-3.5 w-3.5" /> 发版
                </button>
              )}
              <button type="button" onClick={() => onOpenDeploy(d, false)} className="ui-btn h-8">
                <Rocket className="h-3.5 w-3.5" /> 产物 / 回滚
              </button>
              <button
                type="button"
                aria-label={localTarget ? '本机终端' : 'SSH'}
                title={localTarget ? `打开本机部署目录 / 服务 (${d.remote_dir})` : `SSH 到 ${d.host_name}，进入 ${d.remote_dir}`}
                onClick={() => onOpenTerminal(d)}
                className="ui-icon-btn"
              >
                <SquareTerminal className="h-4 w-4" />
              </button>
              <button type="button" aria-label="日志" title="实时日志" onClick={() => onOpenLogs(d)} className="ui-icon-btn">
                <ScrollText className="h-4 w-4" />
              </button>
              <RowMenu
                items={[
                  {
                    label: checkingId === d.id ? '检查状态中…' : '检查运行状态',
                    icon: RefreshCw,
                    disabled: Boolean(checkingId) || (localTarget && !canDeployLocal),
                    onClick: () => void checkOne(d),
                  },
                  {
                    label: '在「本机服务」中查看监控',
                    icon: HardDrive,
                    hidden: !localTarget || !d.local_service_id,
                    onClick: () => openLink({ module: 'local', tab: 'services', ref: d.local_service_id }),
                  },
                  { label: `环境变量${defaultEnvCount + instanceEnvCount ? `（${defaultEnvCount + instanceEnvCount}）` : ''}`, icon: KeyRound, onClick: () => onOpenEnv(d, proj) },
                  { label: d.caddy_enabled ? 'Caddy 反代（已启用）' : 'Caddy 反代', icon: Globe, onClick: () => onOpenCaddy(d) },
                  { label: '启动', icon: Play, hidden: d.process_mode === 'static', disabled: busy, separator: true, onClick: () => control(d, 'start') },
                  { label: '重启', icon: RotateCw, hidden: d.process_mode === 'static', disabled: busy, onClick: () => control(d, 'restart') },
                  { label: '停止', icon: Square, hidden: d.process_mode === 'static', disabled: busy, onClick: () => control(d, 'stop') },
                  { label: '克隆实例', icon: CopyPlus, separator: true, onClick: () => openClone(d) },
                  { label: '发布历史', icon: History, onClick: () => openHistory(d) },
                  { label: '编辑配置', icon: Edit2, onClick: () => openEdit(d) },
                  { label: '解绑实例', icon: Trash2, danger: true, separator: true, onClick: () => remove(d) },
                ]}
              />
            </div>
          )}
        </td>
      </tr>
    )
  }

  const renderTable = (items: Deployment[], showProject: boolean, byHost = false) => (
    <div className="overflow-x-auto">
      <table className="ui-table min-w-[1000px]">
        <thead>
          <tr>
            <th>状态</th>
            <th>{byHost ? '服务' : showProject ? '服务 / 部署目标' : '部署目标'}</th>
            <th>版本</th>
            <th>目录 / 服务名</th>
            <th className="text-right" title="环境变量 / 配置文件">
              变量 / 配置
            </th>
            <th className="w-px text-right">操作</th>
          </tr>
        </thead>
        <tbody>{items.map((d) => renderDeploymentRow(d, showProject, byHost))}</tbody>
      </table>
    </div>
  )

  return (
    <div className="space-y-6">
      {projectId && inspections && <ProjectHealth key={projectId} deployments={deployments} views={inspections}
        localAllowed={canDeployLocal} locate={locate} refresh={onRefresh} />}
      {environmentEditor && <DeploymentEnvironments key={JSON.stringify([environmentEditor.project, environmentEditor.instance?.id])}
        {...environmentEditor} changed={onRefresh} close={() => setEnvironmentEditor(undefined)} />}
      {scoped ? (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 className="text-[15px] font-semibold text-ink">部署实例</h3>
            <p className="mt-0.5 text-[12px] text-muted">
              {deployments.length > 0
                ? `${deployments.length} 个实例，${deployments.filter((d) => runtimeStatus(d) === 'running').length} 个运行中`
                : '支持直接免 SSH 部署到本机，或绑定到一台或多台远程机器发版。'}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {projectId && <button type="button" disabled={!projectById.has(projectId)} className="ui-btn h-8"
              onClick={() => setEnvironmentEditor({ project: projectId })}>部署环境</button>}
            <button disabled={projects.length === 0 || !canCreateAny} onClick={() => openCreate(projectId, 'batch')} className="ui-btn h-8">
              <Layers className="h-4 w-4" /> 批量部署
            </button>
            {canDeployLocal && hosts.length > 0 && (
              <button disabled={projects.length === 0} onClick={() => openCreate(projectId, 'single', true)} className="ui-btn h-8" title="免 SSH / 免 sudo 直接部署到当前机器">
                <HardDrive className="h-4 w-4" /> 部署到本机
              </button>
            )}
            <button
              disabled={projects.length === 0 || !canCreateAny}
              onClick={() => openCreate(projectId, 'single', hosts.length === 0 && canDeployLocal)}
              className="ui-btn ui-btn-primary h-8"
            >
              {hosts.length === 0 && canDeployLocal ? <HardDrive className="h-4 w-4" /> : <Plus className="h-4 w-4" />}
              {hosts.length === 0 && canDeployLocal ? '部署到本机' : '部署到机器'}
            </button>
          </div>
        </div>
      ) : (
        <PageHeader
          title="部署实例"
          description="支持将服务一键部署到本机（免 SSH / 联动本机服务）或多台远程服务器，支持滚动发版、版本回滚、加密环境变量与 Docker / Compose。"
          meta={
            deployments.length > 0 && (
              <>
                <span>
                  <span className="font-medium text-ink">{deployments.length}</span> 个实例
                </span>
                <span>
                  <span className="font-medium text-tone-ok">{deployments.filter((d) => runtimeStatus(d) === 'running').length}</span> 运行中
                </span>
              </>
            )
          }
          actions={
            <>
              {deployments.length > 0 && (
                <button type="button" disabled={inspectingAll} onClick={() => void inspectAll()} className="ui-btn ui-btn-lg" title="探测全部机器与部署实例当前运行状态">
                  {inspectingAll ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />}
                  巡检状态
                </button>
              )}
              {onOpenQuickDeploy && (
                <button disabled={!canCreateAny} onClick={onOpenQuickDeploy} className="ui-btn ui-btn-lg" title="无需 Git，直接选择本地二进制文件或 dist 目录部署到本机或服务器">
                  <Zap className="h-4 w-4" /> 本地快速部署
                </button>
              )}
              {projectId && <button type="button" disabled={!projectById.has(projectId)} className="ui-btn h-8"
              onClick={() => setEnvironmentEditor({ project: projectId })}>部署环境</button>}
            <button disabled={projects.length === 0 || !canCreateAny} onClick={() => openCreate(projectId, 'batch')} className="ui-btn ui-btn-lg">
                <Layers className="h-4 w-4" /> 批量部署
              </button>
              <button
                disabled={projects.length === 0 || !canCreateAny}
                onClick={() => openCreate(projectId, 'single', hosts.length === 0 && canDeployLocal)}
                className="ui-btn ui-btn-primary ui-btn-lg"
              >
                <Plus className="h-4 w-4" /> {hosts.length === 0 && canDeployLocal ? '部署服务到本机' : '绑定服务到机器'}
              </button>
            </>
          }
        />
      )}

      {deployments.length > 0 && !scoped && (
        <Toolbar
          end={
            <Segmented
              value={viewMode}
              onChange={(v) => setViewMode(v as any)}
              options={[
                { value: 'grouped', label: '按服务分组' },
                { value: 'host', label: '按目标分组' },
                { value: 'flat', label: '平铺列表' },
              ]}
            />
          }
        >
          <SearchField value={search} onChange={setSearch} placeholder="搜索服务、机器、实例或域名" />
          {hostId && (
            <button type="button" className="ui-btn h-8" onClick={() => setHostId(null)} title="显示所有目标的实例">
              目标：{filterHostName || '未知'}
              <X className="h-3.5 w-3.5" />
            </button>
          )}
          <Segmented
            value={statusFilter as string}
            onChange={(v) => setStatusFilter(v as any)}
            options={[
              { value: 'all', label: '全部', count: deployments.length },
              { value: 'running', label: '运行中' },
              { value: 'abnormal', label: '停止 / 异常' },
              { value: 'unreleased', label: '未发布' },
            ]}
          />
        </Toolbar>
      )}

      {deployments.length === 0 ? (
        <EmptyState
          icon={Layers}
          title="还没有部署实例"
          description={
            !canCreateAny
              ? localCap.reason
                ? `请先在「机器」中添加至少 1 台远程服务器（当前面板处于受限服务器模式，本机直连已禁用：${localCap.reason}）。`
                : '请先在「机器」中添加至少 1 台机器，再来这里绑定部署实例。'
              : projects.length === 0
                ? '可以直接选择本机二进制文件、源码目录或 dist 产物一键部署到本机或远程服务器（无需配置 SSH）。'
                : canDeployLocal
                  ? '可直接免 SSH 部署到本机（自动加入「本机服务」统一托管监控），也可绑定到一台或多台远程服务器。'
                  : '把项目绑定到目标机器即可发版；也可以直接快速部署本地二进制 / dist 目录或批量部署多台机器。'
          }
          action={
            canCreateAny && (
              <div className="flex flex-wrap items-center justify-center gap-2">
                {onOpenQuickDeploy && !scoped && (
                  <button type="button" onClick={onOpenQuickDeploy} className="ui-btn ui-btn-primary">
                    <Zap className="h-4 w-4" /> 本地快速部署
                  </button>
                )}
                {projects.length > 0 && canDeployLocal && scoped && (
                  <button type="button" onClick={() => openCreate(projectId, 'single', true)} className="ui-btn ui-btn-primary">
                    <HardDrive className="h-4 w-4" /> 部署到本机
                  </button>
                )}
                {projects.length > 0 && (!scoped || hosts.length > 0) && (
                  <button
                    type="button"
                    onClick={() => openCreate(projectId, 'single', hosts.length === 0 && canDeployLocal)}
                    className={(onOpenQuickDeploy && !scoped) || (canDeployLocal && scoped) ? 'ui-btn' : 'ui-btn ui-btn-primary'}
                  >
                    <Plus className="h-4 w-4" /> {scoped ? '部署到远程机器' : hosts.length === 0 && canDeployLocal ? '部署服务到本机' : '绑定服务到机器'}
                  </button>
                )}
              </div>
            )
          }
        />
      ) : filteredDeployments.length === 0 ? (
        <EmptyState
          icon={Search}
          title="没有匹配的部署实例"
          description="调整搜索词或状态筛选。"
          action={
            (search || statusFilter !== 'all') && (
              <button
                type="button"
                onClick={() => {
                  setSearch('')
                  setStatusFilter('all')
                }}
                className="ui-btn"
              >
                清除筛选
              </button>
            )
          }
        />
      ) : viewMode === 'flat' || scoped ? (
        <Card flush>{renderTable(filteredDeployments, !scoped)}</Card>
      ) : viewMode === 'host' ? (
        <div className="space-y-5">
          {groupedByHost.map((grp) => {
            const running = grp.items.filter((x) => runtimeStatus(x) === 'running').length
            const services = new Set(grp.items.map((x) => x.project_id)).size
            const tone = grp.isLocal || grp.host?.status === 'online' ? 'ok' : grp.host?.status === 'offline' ? 'error' : 'neutral'
            return (
              <Card
                key={grp.hostId}
                flush
                title={
                  <span className="flex flex-wrap items-center gap-2">
                    <StatusDot tone={tone} live={tone === 'ok'} />
                    {onOpenHost && (grp.isLocal || grp.host) ? (
                      <button
                        type="button"
                        className="text-ink hover:text-primary hover:underline"
                        onClick={() => onOpenHost(grp.hostId)}
                        title={grp.isLocal ? '在「项目 · 本机」中查看' : '在「机器」中查看'}
                      >
                        {grp.hostName}
                      </button>
                    ) : (
                      grp.hostName
                    )}
                    {grp.hostAddr && <span className="font-mono text-[12px] font-normal text-muted">{grp.hostAddr}</span>}
                    {grp.isLocal && <Tag>本机直连 · 免 SSH</Tag>}
                    <Pill tone={running === grp.items.length ? 'ok' : 'warn'} dot>
                      {running}/{grp.items.length} 运行中
                    </Pill>
                  </span>
                }
                description={`${grp.items.length} 个实例 · ${services} 个服务`}
              >
                {renderTable(grp.items, false, true)}
              </Card>
            )
          })}
        </div>
      ) : (
        <div className="space-y-5">
          {groupedByProject.map((grp) => {
            const runningCount = grp.items.filter((x) => runtimeStatus(x) === 'running').length
            const uniqueHosts = new Set(grp.items.map((x) => x.host_id)).size
            return (
              <Card
                key={grp.items[0].project_id}
                flush
                title={
                  <span className="flex flex-wrap items-center gap-2">
                    {grp.project ? projectLink(grp.project.id, grp.projectName, 'text-ink') : grp.projectName}
                    {grp.project?.slug && <Tag mono>{grp.project.slug}</Tag>}
                    <Pill tone={runningCount === grp.items.length ? 'ok' : 'warn'} dot>
                      {runningCount}/{grp.items.length} 运行中
                    </Pill>
                  </span>
                }
                description={`${grp.items.length} 个实例 · ${uniqueHosts} 个目标`}
                actions={
                  <>
                    {grp.project && (
                      <button type="button" onClick={() => openCreate(grp.project!.id, 'batch')} className="ui-btn">
                        <Plus className="h-3.5 w-3.5" /> 扩容 / 新增实例
                      </button>
                    )}
                    {grp.project && grp.items.length > 0 && (
                      <button
                        type="button"
                        disabled={grp.items.some(needsHostRepair)}
                        title={grp.items.some(needsHostRepair) ? '请先恢复缺失的机器或修复跳板配置' : undefined}
                        onClick={() => onOpenBatchDeploy(grp.project!, grp.items)}
                        className="ui-btn ui-btn-primary"
                      >
                        <Layers className="h-3.5 w-3.5" /> 批量发版
                      </button>
                    )}
                  </>
                }
              >
                {renderTable(grp.items, false)}
              </Card>
            )
          })}
        </div>
      )}

      {/* Deployment Config Modal */}
      {modalOpen && (
        <ModalShell overlayProps={depForm.formProps}>
          <form onSubmit={save} className="flex max-h-[90vh] w-full max-w-3xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
            <div className="flex shrink-0 items-center justify-between border-b border-hairline-soft px-5 py-3.5">
              <span className="font-semibold text-ink">
                {editing
                  ? '编辑部署实例配置'
                  : createMode === 'batch'
                    ? '批量创建多目标 / 多实例部署'
                    : isLocalHost(form.host_id)
                      ? '部署服务到本机'
                      : '绑定服务到目标机器'}
              </span>
              <button type="button" onClick={() => setModalOpen(false)} className="text-muted hover:text-ink" aria-label="关闭">
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5 text-xs">
              {editing ? (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline bg-tone-info-soft px-3.5 py-2.5 text-tone-info">
                  <div>
                    正在编辑：<span className="font-semibold">{editing.project_name}</span> →{' '}
                    <span className="font-semibold">{editing.host_name}</span> ({editing.host_address})
                  </div>
                  <button
                    type="button"
                    onClick={() => openClone(editing)}
                    className="inline-flex items-center gap-1 rounded-md bg-primary/30 px-2 py-1 text-[12px] font-medium text-tone-info hover:bg-primary/50"
                  >
                    <CopyPlus className="h-3 w-3" /> 克隆为新实例
                  </button>
                </div>
              ) : (
                <div className="space-y-3 rounded-lg border border-hairline-soft bg-surface p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="font-medium text-ink">部署模式</span>
                    <div className="inline-flex rounded-lg border border-hairline bg-canvas p-0.5 text-[12px]">
                      <button
                        type="button"
                        onClick={() => setCreateMode('single')}
                        className={`rounded-md px-2.5 py-1 font-medium ${
                          createMode === 'single' ? 'bg-primary text-white' : 'text-muted hover:text-ink'
                        }`}
                      >
                        单实例绑定
                      </button>
                      <button
                        type="button"
                        onClick={() => setCreateMode('batch')}
                        className={`rounded-md px-2.5 py-1 font-medium ${
                          createMode === 'batch' ? 'bg-primary text-white' : 'text-muted hover:text-ink'
                        }`}
                      >
                        多目标 / 多实例批量创建
                      </button>
                    </div>
                  </div>

                  <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-2">
                    <div>
                      <label className="ui-label">选择服务 *</label>
                      <select
                        required
                        value={form.project_id || ''}
                        onChange={(e) => onSelectProject(e.target.value)}
                        className="ui-select"
                      >
                        {projects.map((p) => (
                          <option key={p.id} value={p.id}>
                            {p.name} ({p.service_type})
                          </option>
                        ))}
                      </select>
                    </div>

                    {createMode === 'single' ? (
                      <div>
                        <label className="ui-label">选择部署目标 *</label>
                        <select
                          required
                          value={form.host_id || ''}
                          onChange={(e) => onSelectHost(e.target.value)}
                          className="ui-select"
                        >
                          {!form.host_id && <option value="">请选择可用的部署目标</option>}
                          {canDeployLocal && (
                            <option value={LOCAL_HOST_ID}>
                              {localHostLabel} (127.0.0.1 · 免 SSH 本机直连)
                            </option>
                          )}
                          {hosts.map((h) => (
                            <option key={h.id} value={h.id} disabled={h.jump_unavailable}>
                              {h.jump_unavailable ? '跳板链不可用 · ' : ''}{h.name} ({h.host}
                              {h.jump_host_name ? ` · 经 ${h.jump_host_name}` : ''})
                            </option>
                          ))}
                        </select>
                      </div>
                    ) : (
                      <div className="grid grid-cols-2 gap-2.5">
                        <div>
                          <label className="ui-label">每个目标实例数</label>
                          <input
                            type="number"
                            min={1}
                            max={10}
                            value={replicasPerHost}
                            onChange={(e) => setReplicasPerHost(Math.max(1, Math.min(10, Number(e.target.value) || 1)))}
                            className="ui-input font-mono"
                          />
                        </div>
                        <div>
                          <label className="ui-label">实例命名前缀</label>
                          <input
                            value={instancePrefix}
                            onChange={(e) => setInstancePrefix(e.target.value)}
                            placeholder="如 node / worker"
                            className="ui-input font-mono"
                          />
                        </div>
                      </div>
                    )}
                  </div>

                  {!canDeployLocal && localCap.reason && (
                    <div className="text-[11.5px] text-muted">
                      注：当前面板未启用本机执行（{localCap.reason}），如需部署到当前主机可开启 <code className="font-mono">DASHBORD_ALLOW_EXEC=1</code>。
                    </div>
                  )}

                  {createMode === 'batch' && (
                    <div>
                      <label className="ui-label">勾选部署目标（可多选，共将创建 {batchHostIds.length * replicasPerHost} 个实例）</label>
                      <div className="flex flex-wrap gap-2">
                        {canDeployLocal && (
                          <button
                            type="button"
                            onClick={() => toggleBatchHost(LOCAL_HOST_ID)}
                            className={`flex items-center gap-2 rounded-lg border px-3 py-1.5 transition ${
                              batchHostIds.includes(LOCAL_HOST_ID)
                                ? 'border-hairline-strong bg-tone-info-soft text-tone-info'
                                : 'border-hairline bg-canvas text-muted hover:text-ink'
                            }`}
                          >
                            <span className="h-2 w-2 rounded-full bg-tone-ok" />
                            <HardDrive className="h-3.5 w-3.5" />
                            <span className="font-medium">{localHostLabel}</span>
                            <span className="font-mono text-[11px] opacity-70">127.0.0.1 · 免 SSH</span>
                          </button>
                        )}
                        {hosts.map((h) => {
                          const active = batchHostIds.includes(h.id)
                          return (
                            <button
                              type="button"
                              key={h.id}
                              disabled={!active && h.jump_unavailable}
                              title={h.jump_unavailable ? '请先修复跳板链' : undefined}
                              onClick={() => toggleBatchHost(h.id)}
                              className={`flex items-center gap-2 rounded-lg border px-3 py-1.5 transition ${
                                active
                                  ? 'border-hairline-strong bg-tone-info-soft text-tone-info'
                                  : 'border-hairline bg-canvas text-muted hover:text-ink'
                              }`}
                            >
                              <span
                                className={`h-2 w-2 rounded-full ${
                                  h.status === 'online' ? 'bg-tone-ok' : 'bg-tone-muted'
                                }`}
                              />
                              <span className="font-medium">{h.name}</span>
                              <span className="font-mono text-[11px] opacity-70">{h.host}</span>
                            </button>
                          )
                        })}
                      </div>
                    </div>
                  )}
                </div>
              )}

              <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-4">
                {createMode === 'single' && (
                  <div>
                    <label className="ui-label">实例标识（多实例时填写）</label>
                    <input
                      value={form.instance_name || ''}
                      onChange={(e) => setForm({ ...form, instance_name: e.target.value })}
                      placeholder="如 node-1 / worker-a"
                      className="ui-input font-mono"
                    />
                  </div>
                )}
                <div className={createMode === 'single' ? (form.process_mode === 'process' ? 'sm:col-span-2' : '') : form.process_mode === 'process' ? 'sm:col-span-3' : 'sm:col-span-2'}>
                  <label className="ui-label">
                    {formTargetIsLocalOnly ? '本地部署目录（支持 ~/）' : '目标部署目录'} {createMode === 'batch' ? '(自动追加实例后缀)' : '*'}
                  </label>
                  <input
                    required={createMode === 'single'}
                    value={form.remote_dir || ''}
                    onChange={(e) => setForm({ ...form, remote_dir: e.target.value })}
                    placeholder={formTargetIsLocalOnly ? '~/.dashbord/apps/my-app' : '/opt/dashbord/apps/my-app'}
                    className="ui-input font-mono"
                  />
                </div>
                <div>
                  <label className="ui-label">进程托管模式</label>
                  <select
                    value={form.process_mode || (formTargetIsLocalOnly ? 'process' : 'systemd')}
                    onChange={(e) => {
                      const nextMode = e.target.value as Deployment['process_mode']
                      setForm({
                        ...form,
                        process_mode: nextMode,
                        caddy_enabled: nextMode === 'static' ? true : form.caddy_enabled,
                        caddy_config:
                          nextMode === 'static'
                            ? defaultStaticCaddyConfig(formTargetIsLocalOnly, form.caddy_config)
                            : form.caddy_config,
                      })
                    }}
                    className="ui-select"
                  >
                    {formTargetIsLocalOnly && (
                      <option value="process">本机托管进程（免 sudo 推荐 · 联动「本机服务」）</option>
                    )}
                    <option value="systemd">系统服务托管（Linux: systemd / macOS: launchd）</option>
                    <option value="docker">Docker 容器 / Compose</option>
                    <option value="static">静态文件部署（目录同步 / 可选 Caddy 托管）</option>
                    <option value="legacy">纳管存量服务（自定义命令）</option>
                  </select>
                </div>
                {form.process_mode !== 'process' && (
                  <div>
                    <label className="ui-label">运行用户</label>
                    <input
                      value={form.run_user || ''}
                      onChange={(e) => setForm({ ...form, run_user: e.target.value })}
                      placeholder={formTargetIsLocalOnly ? '留空默认当前用户' : 'ubuntu'}
                      className="ui-input font-mono"
                    />
                  </div>
                )}
              </div>

              {form.process_mode === 'process' && (
                <div className="space-y-2.5 rounded-lg border border-hairline-soft bg-surface p-3.5">
                  <div className="grid grid-cols-12 items-end gap-3">
                    <div className="col-span-8 sm:col-span-9">
                      <label className="ui-label">启动命令 (ExecStart) *</label>
                      <input
                        required
                        value={form.exec_start || ''}
                        onChange={(e) => setForm({ ...form, exec_start: e.target.value })}
                        placeholder="./server --port 8080"
                        className="ui-input font-mono"
                      />
                    </div>
                    <label className="ui-btn ui-btn-lg col-span-4 cursor-pointer sm:col-span-3">
                      <input
                        type="checkbox"
                        checked={form.auto_start ?? true}
                        onChange={(e) => setForm({ ...form, auto_start: e.target.checked })}
                        className=""
                      />
                      <span className="whitespace-nowrap">随面板自启</span>
                    </label>
                  </div>
                  <div className="text-[11.5px] text-muted">
                    以当前登录用户在本机直接拉起守护进程（无需配置 SSH 与 sudo 密码），自动加入「项目 › 本机」实时采集 CPU、内存、监听端口与轮转日志，异常退出自动退避拉起。
                  </div>
                </div>
              )}

              {form.process_mode === 'systemd' && (
                <div className="grid grid-cols-12 items-end gap-3 rounded-lg border border-hairline-soft bg-surface p-3.5">
                  <div className="col-span-4">
                    <label className="ui-label">服务名（systemd 单元 / launchd com.dashbord.&lt;名称&gt;）</label>
                    <input
                      value={form.service_name || ''}
                      onChange={(e) => setForm({ ...form, service_name: e.target.value })}
                      className="ui-input font-mono"
                    />
                  </div>
                  <div className="col-span-5">
                    <label className="ui-label">启动命令 (ExecStart)</label>
                    <input
                      value={form.exec_start || ''}
                      onChange={(e) => setForm({ ...form, exec_start: e.target.value })}
                      placeholder="./server --port 8080"
                      className="ui-input font-mono"
                    />
                  </div>
                  <label className="ui-btn ui-btn-lg col-span-3 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={form.auto_start ?? true}
                      onChange={(e) => setForm({ ...form, auto_start: e.target.checked })}
                      className=""
                    />
                    <span className="whitespace-nowrap">开机自启</span>
                  </label>
                </div>
              )}

              {form.process_mode === 'docker' && (
                <DockerConfigFields
                  value={form.docker_config || defaultDockerConfig()}
                  onChange={(next) => setForm({ ...form, docker_config: next })}
                />
              )}

              {form.process_mode === 'static' && (() => {
                const sc = defaultStaticCaddyConfig(formTargetIsLocalOnly, form.caddy_config)
                const updateSC = (patch: Partial<CaddyConfig>) =>
                  setForm({ ...form, caddy_config: { ...sc, ...patch, serve_static: true } })
                const isDomainMode = sc.mode === 'domain' || sc.mode === 'domain_http' || sc.mode === 'domain_custom_https'
                const baseCurrent = `${(form.remote_dir || (formTargetIsLocalOnly ? '~/.dashbord/apps/my-app' : '/opt/dashbord/apps/my-app')).replace(/\/+$/, '')}/current`
                const rawRoot = (sc.static_root || '').trim()
                const baseRoot = rawRoot
                  ? rawRoot.startsWith('/') || rawRoot.startsWith('~/')
                    ? rawRoot.replace(/\/+$/, '')
                    : `${baseCurrent}/${rawRoot.replace(/^\/+|\/+$/g, '')}`
                  : baseCurrent
                const subClean = (sc.static_sub || '').trim().replace(/^\/+|\/+$/g, '')
                const resolvedRoot = subClean ? `${baseRoot}/${subClean}` : baseRoot
                const rawPfx = (sc.static_prefix || '/').trim().replace(/\/\*$/, '').replace(/\/+$/, '')
                const resolvedPrefix = !rawPfx || rawPfx === '/' ? '/' : rawPfx.startsWith('/') ? `${rawPfx}/*` : `/${rawPfx}/*`
                const upstreams = sc.upstreams || []
                return (
                  <div className="space-y-3 rounded-lg border border-hairline bg-surface p-3.5">
                    <div className="flex items-start justify-between gap-3">
                      <div className="space-y-0.5">
                        <div className="flex items-center gap-1.5 font-medium text-ink">
                          <Globe className="h-3.5 w-3.5 text-tone-info" />
                          <span>启用 Caddy 托管该静态站点</span>
                        </div>
                        <div className="text-[11.5px] text-muted">
                          {form.caddy_enabled
                            ? '发版时自动生成并热重载 Caddy 站点配置（包含域名/端口、静态文件路径、SPA 路由与同域 API 反代）'
                            : '仅将静态文件发布到目标目录并原子切换 current 软链版本（不修改 Caddy，适合已有 Nginx / Apache / 容器挂载目录）'}
                        </div>
                      </div>
                      <input
                        type="checkbox"
                        checked={Boolean(form.caddy_enabled)}
                        onChange={(e) =>
                          setForm({
                            ...form,
                            caddy_enabled: e.target.checked,
                            caddy_config: defaultStaticCaddyConfig(formTargetIsLocalOnly, form.caddy_config),
                          })
                        }
                        className="mt-0.5 h-4 w-4 shrink-0 cursor-pointer"
                      />
                    </div>

                    {!form.caddy_enabled ? (
                      <div className="rounded-lg border border-hairline-soft bg-canvas px-3 py-2 font-mono text-[11.5px] text-muted">
                        纯静态目录模式：每次发版后最新产物固定位于 <span className="text-ink">{baseCurrent}</span>，可直接将自有 Web 服务器根目录指向该路径。
                      </div>
                    ) : sc.use_raw ? (
                      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-canvas px-3 py-2 text-[12px] text-muted">
                        <span>当前实例正在使用手写 Caddyfile 模式，保存时将完整保留手写配置。</span>
                        {editing && (
                          <button
                            type="button"
                            onClick={() => {
                              setModalOpen(false)
                              onOpenCaddy(editing)
                            }}
                            className="font-medium text-tone-info hover:underline"
                          >
                            打开完整 Caddy 编排器 →
                          </button>
                        )}
                      </div>
                    ) : (
                      <div className="space-y-3 border-t border-hairline-soft pt-3">
                        <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-2">
                          <div>
                            <label className="ui-label">访问协议与端口模式</label>
                            <select
                              value={sc.mode}
                              onChange={(e) => updateSC({ mode: e.target.value as CaddyConfig['mode'] })}
                              className="ui-select"
                            >
                              <option value="domain">公网域名自动 HTTPS (占用 443)</option>
                              <option value="domain_custom_https">域名自定义 HTTPS 端口 (如 :8443，避开 443)</option>
                              <option value="domain_http">域名仅 HTTP (仅走 80，避开 443)</option>
                              <option value="port">纯端口 / 内网访问 (http://:端口)</option>
                              <option value="internal_tls">内网自签 HTTPS (tls internal)</option>
                            </select>
                          </div>
                          <div>
                            <label className="ui-label">
                              {isDomainMode ? '监听域名 *' : '监听地址 / 端口 *'}
                            </label>
                            <input
                              required={Boolean(form.caddy_enabled)}
                              value={sc.listen_addr}
                              onChange={(e) => updateSC({ listen_addr: e.target.value })}
                              placeholder={
                                sc.mode === 'domain_custom_https'
                                  ? 'web.example.com:8443'
                                  : isDomainMode
                                  ? cfConfig?.default_zone_name
                                    ? `web.${cfConfig.default_zone_name}`
                                    : 'web.example.com'
                                  : ':8080'
                              }
                              className="ui-input font-mono"
                            />
                          </div>
                        </div>

                        {isDomainMode && !formTargetIsLocalOnly && cfConfig?.configured && (
                          <div className="flex flex-wrap items-center gap-4 rounded-lg border border-hairline bg-tone-warn-soft px-3 py-2 text-[12px] text-tone-warn">
                            <label className="flex cursor-pointer items-center gap-1.5 font-medium">
                              <input
                                type="checkbox"
                                checked={syncStaticCF}
                                onChange={(e) => setSyncStaticCF(e.target.checked)}
                              />
                              <Cloud className="h-3.5 w-3.5 text-tone-warn" />
                              使用当前托管的 Cloudflare DNS 解析该域名（其他平台管理域名请保持不勾选）
                            </label>
                            {syncStaticCF && (
                              <label className="flex cursor-pointer items-center gap-1.5">
                                <input
                                  type="checkbox"
                                  checked={staticCFProxied}
                                  onChange={(e) => setStaticCFProxied(e.target.checked)}
                                />
                                开启小黄云代理 (Proxied)
                              </label>
                            )}
                          </div>
                        )}

                        <div className="grid grid-cols-1 items-end gap-2.5 sm:grid-cols-3">
                          <div>
                            <label className="ui-label">URL 访问路径前缀</label>
                            <input
                              value={sc.static_prefix ?? '/'}
                              onChange={(e) => updateSC({ static_prefix: e.target.value })}
                              placeholder="/ 或 /admin"
                              className="ui-input font-mono"
                            />
                          </div>
                          <div>
                            <label className="ui-label">产物内子目录（可选）</label>
                            <input
                              value={sc.static_sub || ''}
                              onChange={(e) => updateSC({ static_sub: e.target.value })}
                              placeholder="留空即 current，如 dist"
                              className="ui-input font-mono"
                            />
                          </div>
                          <div>
                            <label className="ui-label">自定义静态根目录（可选）</label>
                            <input
                              value={sc.static_root || ''}
                              onChange={(e) => updateSC({ static_root: e.target.value })}
                              placeholder={baseCurrent}
                              className="ui-input font-mono"
                            />
                          </div>
                        </div>

                        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline-soft bg-canvas px-3 py-2 text-[12px]">
                          <div className="font-mono text-[11.5px] text-muted">
                            路径映射预览：<span className="text-ink">{resolvedPrefix}</span> → <span className="text-ink">{resolvedRoot}</span>
                          </div>
                          <div className="flex flex-wrap items-center gap-4">
                            <label className="flex cursor-pointer items-center gap-1.5 text-ink">
                              <input
                                type="checkbox"
                                checked={sc.spa_fallback ?? true}
                                onChange={(e) => updateSC({ spa_fallback: e.target.checked })}
                              />
                              SPA 单页路由兜底 (try_files)
                            </label>
                            <label className="flex cursor-pointer items-center gap-1.5 text-ink">
                              <input
                                type="checkbox"
                                checked={Boolean(sc.browse_files)}
                                onChange={(e) => updateSC({ browse_files: e.target.checked })}
                              />
                              允许目录列表 (browse)
                            </label>
                          </div>
                        </div>

                        <div className="space-y-2 rounded-lg border border-hairline-soft bg-canvas p-2.5">
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <span className="font-medium text-ink">同域后端接口反代（可选，如 /api/* 转发到后端端口）</span>
                            <div className="flex items-center gap-2">
                              {editing && (
                                <button
                                  type="button"
                                  onClick={() => {
                                    setModalOpen(false)
                                    onOpenCaddy(editing)
                                  }}
                                  className="text-[11.5px] text-tone-info hover:underline"
                                >
                                  高级 Caddy 编排 →
                                </button>
                              )}
                              <button
                                type="button"
                                onClick={() =>
                                  updateSC({
                                    upstreams: [...upstreams, { path: '/api/*', target: '127.0.0.1:8080', strip_prefix: false, websocket: false }],
                                  })
                                }
                                className="ui-btn h-7 px-2 text-[12px]"
                              >
                                <Plus className="h-3 w-3" /> 添加接口反代
                              </button>
                            </div>
                          </div>
                          {upstreams.map((up, idx) => (
                            <div key={idx} className="flex flex-wrap items-center gap-2">
                              <input
                                value={up.path}
                                onChange={(e) => {
                                  const next = [...upstreams]
                                  next[idx] = { ...up, path: e.target.value }
                                  updateSC({ upstreams: next })
                                }}
                                placeholder="/api/*"
                                className="ui-input w-32 font-mono"
                              />
                              <span className="text-muted">→</span>
                              <input
                                value={up.target}
                                onChange={(e) => {
                                  const next = [...upstreams]
                                  next[idx] = { ...up, target: e.target.value }
                                  updateSC({ upstreams: next })
                                }}
                                placeholder="127.0.0.1:8080"
                                className="ui-input min-w-[160px] flex-1 font-mono"
                              />
                              <label className="flex cursor-pointer items-center gap-1 text-[12px] text-muted">
                                <input
                                  type="checkbox"
                                  checked={up.strip_prefix}
                                  onChange={(e) => {
                                    const next = [...upstreams]
                                    next[idx] = { ...up, strip_prefix: e.target.checked }
                                    updateSC({ upstreams: next })
                                  }}
                                />
                                剥离前缀 (handle_path)
                              </label>
                              <button
                                type="button"
                                onClick={() => updateSC({ upstreams: upstreams.filter((_, i) => i !== idx) })}
                                className="p-1 text-muted hover:text-tone-error"
                                aria-label="移除反代规则"
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </button>
                            </div>
                          ))}
                        </div>
                      </div>
                    )}
                  </div>
                )
              })()}

              {form.process_mode === 'legacy' && (
                <div className="space-y-2.5 rounded-lg border border-hairline border-l-[3px] border-l-tone-warn bg-canvas shadow-xs p-3.5">
                  <div className="font-medium text-tone-warn">存量老服务纳管命令（巡检大盘与一键拉起将调用这些命令）</div>
                  <div className="grid grid-cols-2 gap-2.5">
                    <div>
                      <label className="ui-label">存活检测命令（退出码 0 视为运行中）</label>
                      <input
                        value={form.legacy_check_cmd || ''}
                        onChange={(e) => setForm({ ...form, legacy_check_cmd: e.target.value })}
                        placeholder="pgrep -f my-old-app"
                        className="ui-input font-mono"
                      />
                    </div>
                    <div>
                      <label className="ui-label">自定义日志文件路径（用于实时追踪）</label>
                      <input
                        value={form.legacy_log_path || ''}
                        onChange={(e) => setForm({ ...form, legacy_log_path: e.target.value })}
                        placeholder="/var/log/my-app.log"
                        className="ui-input font-mono"
                      />
                    </div>
                    <div>
                      <label className="ui-label">启动命令</label>
                      <input
                        value={form.legacy_start_cmd || ''}
                        onChange={(e) => setForm({ ...form, legacy_start_cmd: e.target.value })}
                        placeholder="bash start.sh 或 pm2 start app"
                        className="ui-input font-mono"
                      />
                    </div>
                    <div>
                      <label className="ui-label">停止命令</label>
                      <input
                        value={form.legacy_stop_cmd || ''}
                        onChange={(e) => setForm({ ...form, legacy_stop_cmd: e.target.value })}
                        placeholder="bash stop.sh 或 pkill -f my-old-app"
                        className="ui-input font-mono"
                      />
                    </div>
                  </div>
                </div>
              )}

              {/* Health Check */}
              <div className="grid grid-cols-12 items-end gap-3 rounded-lg border border-hairline-soft bg-surface p-3.5">
                <div className="col-span-3">
                  <label className="ui-label">部署后健康检查</label>
                  <select
                    value={form.health_check_type || 'none'}
                    onChange={(e) => setForm({ ...form, health_check_type: e.target.value as any })}
                    className="ui-select"
                  >
                    <option value="none">不检查</option>
                    <option value="tcp">TCP 端口探测</option>
                    <option value="http">HTTP 状态码 2xx</option>
                  </select>
                </div>
                <div className="col-span-6">
                  <label className="ui-label">检查目标（在目标机本地探测）</label>
                  <input
                    value={form.health_check_target || ''}
                    onChange={(e) => setForm({ ...form, health_check_target: e.target.value })}
                    placeholder={form.health_check_type === 'http' ? 'http://127.0.0.1:8080/health' : '127.0.0.1:8080'}
                    className="ui-input font-mono"
                  />
                </div>
                <div className="col-span-3">
                  <label className="ui-label">超时（秒）</label>
                  <input
                    type="number"
                    value={form.health_check_timeout ?? 15}
                    onChange={(e) => setForm({ ...form, health_check_timeout: Number(e.target.value) || 15 })}
                    className="ui-input font-mono"
                  />
                </div>
              </div>

              {/* Isolated Per-instance Env Vars */}
              <EnvVarsEditor
                title="实例专属环境变量（AES-256-GCM 加密落盘，写入 shared/.env，同名覆盖服务默认值）"
                subtitle="支持表格编辑与粘贴 .env 文本，自动注入 systemd EnvironmentFile 与 Docker --env-file"
                value={form.env_vars || []}
                onChange={(next) => setForm({ ...form, env_vars: next })}
                inherited={selectedProjectForForm?.default_env_vars}
              />

              {/* Persistent Runtime Seed-Once & Protected Config Paths */}
              {form.process_mode !== 'legacy' && (
                <SharedPathsEditor
                  value={form.shared_paths || []}
                  inherited={selectedProjectForForm?.shared_paths || []}
                  localDir={selectedProjectForForm?.local_dir || ''}
                  deploymentId={editing?.id}
                  onChange={(next) =>
                    setForm({
                      ...form,
                      shared_paths: next,
                      shared_dirs: next.filter((r) => r.mode === 'seed_once').map((r) => r.path),
                    })
                  }
                  onPickerOpenChange={setSharedPickerOpen}
                  onNotify={onNotify}
                />
              )}

              {/* Isolated Per-host Config Files */}
              <div className="space-y-2.5 rounded-lg border border-hairline-soft bg-surface p-3.5">
                <div className="flex items-center justify-between">
                  <span className="flex items-center gap-1.5 font-medium text-ink">
                    <FileCode2 className="h-3.5 w-3.5 text-tone-info" />
                    单机独立配置文件（加密落盘，写入 shared/&lt;路径&gt; 并自动软链进版本目录）
                  </span>
                  <button
                    type="button"
                    onClick={() =>
                      setForm({ ...form, config_files: [...(form.config_files || []), { path: 'config.yaml', content: '' }] })
                    }
                    className="ui-btn h-7 px-2.5 text-[12px]"
                  >
                    <Plus className="h-3 w-3" /> 添加配置文件
                  </button>
                </div>
                {(form.config_files || []).map((cf, i) => (
                  <div key={i} className="space-y-1.5 rounded-lg border border-hairline-soft bg-canvas p-2.5">
                    <div className="flex items-center gap-2">
                      <input
                        value={cf.path}
                        onChange={(e) => {
                          const next = [...(form.config_files || [])]
                          next[i] = { ...cf, path: e.target.value }
                          setForm({ ...form, config_files: next })
                        }}
                        placeholder="相对路径，如 config/prod.yaml"
                        className="ui-input flex-1 font-mono"
                      />
                      <button
                        type="button"
                        onClick={() => setForm({ ...form, config_files: (form.config_files || []).filter((_, idx) => idx !== i) })}
                        className="p-1 text-muted hover:text-tone-error"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                    <textarea
                      rows={4}
                      value={cf.content}
                      onChange={(e) => {
                        const next = [...(form.config_files || [])]
                        next[i] = { ...cf, content: e.target.value }
                        setForm({ ...form, config_files: next })
                      }}
                      placeholder="输入该机器专属的配置内容..."
                      className="ui-textarea font-mono text-[12px]"
                    />
                  </div>
                ))}
              </div>
            </div>

            <div className="flex shrink-0 justify-end gap-2 border-t border-hairline-soft bg-surface px-5 py-3">
              <button type="button" onClick={() => setModalOpen(false)} className="inline-flex h-9 items-center rounded-lg px-3.5 text-xs text-muted hover:bg-surface-strong">
                取消
              </button>
              <button
                type="submit"
                disabled={saving}
                className="ui-btn ui-btn-primary"
              >
                {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {editing ? '保存配置草稿' : createMode === 'batch' ? `批量创建 (${batchHostIds.length * replicasPerHost} 实例)` : '创建部署实例'}
              </button>
            </div>
          </form>
        </ModalShell>
      )}

      {/* Release Audit History Modal */}
      {historyDep && (
        <ModalShell>
          <div className="flex max-h-[82vh] w-full max-w-3xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
            <div className="flex shrink-0 items-center justify-between border-b border-hairline-soft px-5 py-3.5">
              <span className="font-semibold text-ink">
                发版历史记录 · {historyDep.project_name} @ {historyDep.host_name}
                {historyDep.instance_name ? ` (${historyDep.instance_name})` : ''}
              </span>
              <button onClick={() => setHistoryDep(null)} className="text-muted hover:text-ink" aria-label="关闭">
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-5">
              {historyState === 'loading' ? (
                <div className="py-8 text-center text-xs text-muted">正在读取发布记录…</div>
              ) : historyState === 'failed' ? (
                <div className="py-8 text-center text-xs text-tone-warn">
                  读取发布记录失败 <button type="button" className="ui-btn" onClick={() => openHistory(historyDep)}>重试</button>
                </div>
              ) : releases.length === 0 ? (
                <div className="py-8 text-center text-xs text-muted">暂无发布记录</div>
              ) : (
                releases.map((r) => (
                  <details key={r.id} className="rounded-lg border border-hairline-soft bg-surface">
                    <summary className="flex cursor-pointer items-center justify-between px-3.5 py-2.5 text-xs">
                      <div className="flex items-center gap-2 font-mono">
                        <span
                          className={`rounded px-1.5 py-0.5 text-[11px] ${
                            r.status === 'success'
                              ? 'bg-tone-ok-soft text-tone-ok'
                              : r.status === 'failed'
                              ? 'bg-tone-error-soft text-tone-error'
                              : 'bg-tone-warn-soft text-tone-warn'
                          }`}
                        >
                          {r.status === 'unverified' ? '待核实' : r.status === 'failed' ? '失败' : r.status === 'success' ? '成功' : '执行中'}
                        </span>
                        <span className="text-ink">{r.version || '无版本目录'}</span>
                        <span className="text-muted">({r.action})</span>
                      </div>
                      <span className="text-muted">{formatTime(r.started_at)}</span>
                    </summary>
                    {/* 版本是本次尝试的目标。远端写入与本机记录可能分离，不能据此推断哪个版本正在运行。 */}
                    {r.status === 'unverified' && (
                      <p className="px-3.5 pb-2 text-xs text-tone-warn">请先核对实际版本、配置和服务状态，避免重复执行。</p>
                    )}
                    <RecoveryDetails release={r} />
                    {r.artifact_id && <p className="break-all px-3.5 pb-2 font-mono text-xs text-muted">产物 ID　{r.artifact_id}</p>}
                    <pre className="max-h-60 overflow-auto border-t border-hairline-soft ui-code p-3 font-mono text-[12px] text-body">
                      {r.log_output || '(无日志)'}
                    </pre>
                  </details>
                ))
              )}
            </div>
          </div>
        </ModalShell>
      )}
    </div>
  )
}

/** 接收 release（Release，本机发布流水），返回恢复明细或空节点，无异常。明细仅代表执行当时的结果。 */
function RecoveryDetails({ release }: { release: Release }) {
  const rows = recoveryRows(release.recovery)
  if (!rows.length) return null
  return (
    <section className="mx-3.5 mb-3 rounded border border-hairline-soft bg-canvas p-3 text-xs">
      <h4 className="mb-2 font-medium text-ink">{release.action === 'rollback' ? '手动回滚核对' : '发布失败与恢复记录'}</h4>
      <dl className="grid gap-1.5 sm:grid-cols-2">
        {/* 每行接收固定标签和值（字符串），返回独立检查项。未观察的维度不补写成功状态。 */}
        {rows.map(([label, value]) => (
          <div key={label} className="flex flex-wrap gap-x-2">
            <dt className="text-muted">{label}</dt><dd className="text-body">{value}</dd>
          </div>
        ))}
      </dl>
      <p className="mt-2 text-muted">记录仅反映当次检查。数据库、共享数据和钩子产生的外部变更需另行核实。</p>
    </section>
  )
}
