import { useMemo, useState } from 'react'
import {
  Container,
  CopyPlus,
  Edit2,
  ExternalLink,
  FileCode2,
  Globe,
  History,
  KeyRound,
  Layers,
  LayoutGrid,
  List,
  Loader2,
  Play,
  Plus,
  Rocket,
  RotateCw,
  ScrollText,
  Search,
  Square,
  Trash2,
  X,
  Zap,
} from 'lucide-react'
import { api, formatTime, getCaddyFileKey, getCaddyLiveUrl } from '../../../api'
import type { ConfirmState } from '../../../components/ConfirmModal'
import { defaultDockerConfig, DockerConfigFields } from '../components/DockerConfigFields'
import { EnvVarsEditor } from '../../../components/EnvVarsEditor'
import { useEscape } from '../../../hooks/useEscape'
import { StatusBadge } from './OverviewPage'
import type { Deployment, Host, Project, Release } from '../../../types'

interface Props {
  deployments: Deployment[]
  projects: Project[]
  hosts: Host[]
  onRefresh: () => void
  onOpenDeploy: (d: Deployment, autoStart?: boolean) => void
  onOpenBatchDeploy: (p: Project, instances: Deployment[]) => void
  onOpenEnv: (d: Deployment, p?: Project) => void
  onOpenLogs: (d: Deployment) => void
  onOpenCaddy: (d: Deployment) => void
  onRequestConfirm: (state: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
}

export function DeploymentsPage({
  deployments,
  projects,
  hosts,
  onRefresh,
  onOpenDeploy,
  onOpenBatchDeploy,
  onOpenEnv,
  onOpenLogs,
  onOpenCaddy,
  onRequestConfirm,
  onNotify,
}: Props) {
  const [viewMode, setViewMode] = useState<'grouped' | 'flat'>('grouped')
  const [search, setSearch] = useState('')
  const [statusFilter, setStatusFilter] = useState<'all' | 'running' | 'abnormal' | 'unreleased'>('all')

  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState<Deployment | null>(null)
  const [createMode, setCreateMode] = useState<'single' | 'batch'>('single')
  const [batchHostIds, setBatchHostIds] = useState<string[]>([])
  const [replicasPerHost, setReplicasPerHost] = useState(1)
  const [instancePrefix, setInstancePrefix] = useState('')
  const [form, setForm] = useState<Partial<Deployment>>({})
  const [saving, setSaving] = useState(false)
  const [busyId, setBusyId] = useState<string | null>(null)
  const [historyDep, setHistoryDep] = useState<Deployment | null>(null)
  const [releases, setReleases] = useState<Release[]>([])

  useEscape(modalOpen && !saving, () => setModalOpen(false))
  useEscape(Boolean(historyDep), () => setHistoryDep(null))

  const projectById = useMemo(() => {
    const m = new Map<string, Project>()
    for (const p of projects) m.set(p.id, p)
    return m
  }, [projects])

  const filteredDeployments = useMemo(() => {
    const q = search.trim().toLowerCase()
    return deployments.filter((d) => {
      if (statusFilter === 'running' && d.runtime_status !== 'running') return false
      if (statusFilter === 'abnormal' && d.runtime_status !== 'stopped' && d.runtime_status !== 'failed') return false
      if (statusFilter === 'unreleased' && d.current_release) return false
      if (!q) return true
      return (
        (d.project_name || '').toLowerCase().includes(q) ||
        (d.host_name || '').toLowerCase().includes(q) ||
        (d.host_address || '').toLowerCase().includes(q) ||
        (d.instance_name || '').toLowerCase().includes(q) ||
        d.service_name.toLowerCase().includes(q) ||
        (d.caddy_config?.listen_addr || '').toLowerCase().includes(q)
      )
    })
  }, [deployments, search, statusFilter])

  const groupedByProject = useMemo(() => {
    const map = new Map<string, { project?: Project; projectName: string; items: Deployment[] }>()
    for (const d of filteredDeployments) {
      const existing = map.get(d.project_id)
      if (existing) {
        existing.items.push(d)
      } else {
        map.set(d.project_id, {
          project: projectById.get(d.project_id),
          projectName: d.project_name || '未知服务',
          items: [d],
        })
      }
    }
    return Array.from(map.values())
  }, [filteredDeployments, projectById])

  const defaultModeForProject = (p?: Project): Deployment['process_mode'] => {
    if (!p) return 'systemd'
    if (p.service_type === 'frontend') return 'static'
    if (p.service_type === 'docker') return 'docker'
    if (p.service_type === 'legacy') return 'legacy'
    return 'systemd'
  }

  const openCreate = (preselectProjectId?: string, initialCreateMode: 'single' | 'batch' = 'single') => {
    const p = (preselectProjectId ? projectById.get(preselectProjectId) : undefined) || projects[0]
    const h = hosts[0]
    setEditing(null)
    setCreateMode(initialCreateMode)
    setBatchHostIds(h ? [h.id] : [])
    setReplicasPerHost(1)
    setInstancePrefix('')
    setForm({
      project_id: p?.id || '',
      host_id: h?.id || '',
      instance_name: '',
      remote_dir: p?.default_remote_dir || '',
      process_mode: defaultModeForProject(p),
      service_name: p ? `dashbord-${p.slug}` : '',
      exec_start: p?.default_exec_start || '',
      run_user: h?.username || 'ubuntu',
      auto_start: true,
      env_vars: [],
      config_files: [],
      docker_config: p?.default_docker_config ? { ...defaultDockerConfig(), ...p.default_docker_config } : defaultDockerConfig(),
      legacy_check_cmd: '',
      legacy_start_cmd: '',
      legacy_stop_cmd: '',
      legacy_log_path: '',
      health_check_type: 'none',
      health_check_target: '',
      health_check_timeout: 15,
      caddy_enabled: p?.service_type === 'frontend',
    })
    setModalOpen(true)
  }

  const openClone = (src: Deployment) => {
    const p = projectById.get(src.project_id)
    const baseDir = p?.default_remote_dir || `/opt/dashbord/apps/${src.project_slug || 'app'}`
    const nextInst = src.instance_name ? `${src.instance_name}-copy` : 'node-2'
    setEditing(null)
    setCreateMode('single')
    setForm({
      ...src,
      id: undefined,
      instance_name: nextInst,
      remote_dir: `${baseDir}-${nextInst}`,
      service_name: `dashbord-${src.project_slug || 'app'}-${nextInst}`,
      docker_config: {
        ...defaultDockerConfig(),
        ...(src.docker_config || {}),
        container_name: '',
      },
      env_vars: (src.env_vars || []).map((kv) => ({ ...kv })),
      config_files: (src.config_files || []).map((cf) => ({ ...cf })),
      caddy_enabled: false,
    })
    setModalOpen(true)
    onNotify('已克隆实例配置，请确认目标机器、实例标识或监听端口后保存')
  }

  const openEdit = (d: Deployment) => {
    setEditing(d)
    setCreateMode('single')
    setForm({
      ...d,
      docker_config: { ...defaultDockerConfig(), ...(d.docker_config || {}) },
    })
    setModalOpen(true)
  }

  const onSelectProject = (projectId: string) => {
    const p = projects.find((x) => x.id === projectId)
    setForm((prev) => ({
      ...prev,
      project_id: projectId,
      remote_dir: p?.default_remote_dir || prev.remote_dir,
      service_name: p ? `dashbord-${p.slug}` : prev.service_name,
      exec_start: p?.default_exec_start || prev.exec_start,
      process_mode: defaultModeForProject(p),
      docker_config: p?.default_docker_config ? { ...defaultDockerConfig(), ...p.default_docker_config } : defaultDockerConfig(),
      caddy_enabled: p?.service_type === 'frontend',
    }))
  }

  const onSelectHost = (hostId: string) => {
    const h = hosts.find((x) => x.id === hostId)
    setForm((prev) => ({ ...prev, host_id: hostId, run_user: h?.username || prev.run_user }))
  }

  const toggleBatchHost = (hostId: string) => {
    setBatchHostIds((prev) => (prev.includes(hostId) ? prev.filter((x) => x !== hostId) : [...prev, hostId]))
  }

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    try {
      if (editing) {
        await api(`/api/deployments/${editing.id}`, { method: 'PUT', body: JSON.stringify(form) })
        onNotify('部署实例配置已保存')
      } else if (createMode === 'batch') {
        if (batchHostIds.length === 0) {
          onNotify('请至少选择一台目标机器', true)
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
        onNotify(`已批量创建 ${created.length} 个部署实例，可使用「批量发版」一键推送！`)
      } else {
        await api('/api/deployments', { method: 'POST', body: JSON.stringify(form) })
        onNotify('已创建部署实例，现在可一键部署')
      }
      setModalOpen(false)
      onRefresh()
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSaving(false)
    }
  }

  const control = async (d: Deployment, action: 'start' | 'stop' | 'restart') => {
    setBusyId(d.id)
    try {
      await api(`/api/deployments/${d.id}/control`, { method: 'POST', body: JSON.stringify({ action }) })
      onNotify(`${d.project_name} @ ${d.host_name} 已执行 ${action}`)
      onRefresh()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBusyId(null)
    }
  }

  const openHistory = async (d: Deployment) => {
    setHistoryDep(d)
    const list = await api<Release[]>(`/api/deployments/${d.id}/releases`).catch(() => [])
    setReleases(list)
  }

  const remove = (d: Deployment) => {
    const instSuffix = d.instance_name ? ` (${d.instance_name})` : ''
    const options = []
    if (d.process_mode !== 'static') {
      options.push({
        id: 'cleanup_service',
        label:
          d.process_mode === 'docker'
            ? `同时停止并移除远端 Docker 容器 / Compose (${d.service_name})`
            : `同时停止并卸载远端 systemd 服务 (${d.service_name})`,
        defaultChecked: Boolean(d.current_release || d.runtime_status === 'running'),
      })
    }
    if (d.caddy_enabled) {
      options.push({
        id: 'cleanup_caddy',
        label: `同时移除远端 Caddy 站点配置 (/etc/caddy/conf.d/${getCaddyFileKey(d)}.caddy)`,
        defaultChecked: true,
      })
    }
    options.push({
      id: 'cleanup_files',
      label: `彻底删除远端部署目录 (${d.remote_dir})`,
      hint: '危险操作：默认不勾选，勾选后将清理该实例远端代码与 shared 配置',
      defaultChecked: false,
      danger: true,
    })

    onRequestConfirm({
      title: `解绑并清理部署实例 · ${d.project_name}${instSuffix}`,
      description: `即将从机器「${d.host_name} (${d.host_address})」移除此实例。你可以按需勾选是否同步清理远端资源：`,
      options,
      confirmLabel: '确认移除',
      danger: true,
      onConfirm: async (checked) => {
        const qs = new URLSearchParams()
        if (checked.cleanup_service) qs.set('cleanup_service', '1')
        if (checked.cleanup_caddy) qs.set('cleanup_caddy', '1')
        if (checked.cleanup_files) qs.set('cleanup_files', '1')
        try {
          await api(`/api/deployments/${d.id}?${qs.toString()}`, { method: 'DELETE' })
          onNotify('已移除部署实例' + (qs.toString() ? '并完成远端清理' : ''))
          onRefresh()
        } catch (err: any) {
          onNotify(err.message, true)
          onRequestConfirm({
            title: '远端清理未成功，是否仅强制移除本地记录？',
            description: `原因：${err.message}。若目标机器已下线或不可达，可强制仅删除本地数据库记录。`,
            confirmLabel: '强制删除本地记录',
            danger: true,
            onConfirm: async () => {
              await api(`/api/deployments/${d.id}?force=1`, { method: 'DELETE' })
              onNotify('已强制移除本地部署记录')
              onRefresh()
            },
          })
        }
      },
    })
  }

  const selectedProjectForForm = form.project_id ? projectById.get(form.project_id) : undefined

  const renderDeploymentCard = (d: Deployment, compactHeader = false) => {
    const proj = projectById.get(d.project_id)
    const defaultEnvCount = proj?.default_env_vars?.length || 0
    const instanceEnvCount = d.env_vars?.length || 0
    const liveUrl = getCaddyLiveUrl(d)
    return (
      <div key={d.id} className="ui-card overflow-hidden">
        {/* Top row: identity + primary actions */}
        <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3.5">
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <StatusBadge status={d.runtime_status} />
              {!compactHeader && (
                <>
                  <span className="font-semibold text-slate-100">{d.project_name}</span>
                  <span className="text-slate-600">→</span>
                </>
              )}
              <span className="font-medium text-indigo-300">{d.host_name}</span>
              <span className="font-mono text-xs text-slate-500">({d.host_address})</span>
              {d.instance_name && (
                <span className="rounded bg-amber-500/15 px-1.5 py-0.5 font-mono text-[10px] font-medium text-amber-300 ring-1 ring-inset ring-amber-500/25">
                  实例: {d.instance_name}
                </span>
              )}
              <span
                className={`inline-flex items-center gap-1 rounded px-1.5 py-0.5 font-mono text-[10px] ${
                  d.process_mode === 'docker' ? 'bg-sky-500/15 text-sky-300' : 'bg-slate-800 text-slate-300'
                }`}
              >
                {d.process_mode === 'docker' && <Container className="h-2.5 w-2.5" />}
                {d.process_mode === 'docker'
                  ? `docker:${d.docker_config?.deploy_mode || 'dockerfile'}`
                  : d.process_mode}
              </span>
              {d.auto_start && d.process_mode === 'systemd' && (
                <span className="rounded bg-emerald-500/15 px-1.5 py-0.5 text-[10px] text-emerald-300">开机自启</span>
              )}
              {d.caddy_enabled &&
                (liveUrl ? (
                  <a
                    href={liveUrl}
                    target="_blank"
                    rel="noreferrer"
                    className="inline-flex items-center gap-1 rounded bg-cyan-500/15 px-1.5 py-0.5 font-mono text-[10px] text-cyan-300 transition hover:bg-cyan-500/25"
                    title={`点击在新标签页访问 ${liveUrl}`}
                  >
                    Caddy: {d.caddy_config?.listen_addr || '已启用'}
                    <ExternalLink className="h-2.5 w-2.5" />
                  </a>
                ) : (
                  <span className="rounded bg-cyan-500/15 px-1.5 py-0.5 font-mono text-[10px] text-cyan-300">
                    Caddy: {d.caddy_config?.listen_addr || '已启用'}
                  </span>
                ))}
            </div>
          </div>

          <div className="flex shrink-0 flex-wrap items-center gap-1.5">
            {d.process_mode !== 'legacy' && (
              <button
                onClick={() => onOpenDeploy(d, true)}
                className="inline-flex h-8 items-center gap-1 whitespace-nowrap rounded-lg bg-indigo-600 px-3 text-xs font-medium text-white shadow-sm hover:bg-indigo-500"
                title="点一下直接开跑构建与增量部署（支持后台脱离运行）"
              >
                <Zap className="h-3.5 w-3.5" /> 一键发版
              </button>
            )}
            <button
              onClick={() => onOpenDeploy(d, false)}
              className="inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded-lg border border-indigo-500/40 bg-indigo-500/15 px-2.5 text-xs font-medium text-indigo-300 hover:bg-indigo-500/25"
            >
              <Rocket className="h-3.5 w-3.5" /> 产物 / 回滚
            </button>
            <button
              onClick={() => onOpenEnv(d, proj)}
              className="inline-flex h-8 items-center gap-1 whitespace-nowrap rounded-lg border border-amber-500/35 bg-amber-500/10 px-2.5 text-xs font-medium text-amber-300 hover:bg-amber-500/20"
              title="查看并编辑环境变量，支持一键保存并同步重启"
            >
              <KeyRound className="h-3.5 w-3.5" /> 环境变量
              {defaultEnvCount + instanceEnvCount > 0 && (
                <span className="rounded bg-amber-500/20 px-1 font-mono text-[10px]">
                  {defaultEnvCount + instanceEnvCount}
                </span>
              )}
            </button>
            <button
              onClick={() => onOpenCaddy(d)}
              className="inline-flex h-8 items-center gap-1 whitespace-nowrap rounded-lg border border-cyan-500/35 bg-cyan-500/10 px-2.5 text-xs font-medium text-cyan-300 hover:bg-cyan-500/20"
            >
              <Globe className="h-3.5 w-3.5" /> Caddy
            </button>
            <button
              onClick={() => onOpenLogs(d)}
              className="inline-flex h-8 items-center gap-1 whitespace-nowrap rounded-lg border border-slate-700 bg-slate-800 px-2.5 text-xs font-medium text-slate-200 hover:bg-slate-700"
            >
              <ScrollText className="h-3.5 w-3.5" /> 日志
            </button>
          </div>
        </div>

        {/* Bottom bar: structured metadata + secondary process/config controls */}
        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-slate-800/70 bg-slate-950/45 px-4 py-2">
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 font-mono text-[11px] text-slate-400">
            <span className="break-all">目录: {d.remote_dir}</span>
            <span>服务名: {d.service_name}</span>
            <span>版本: {d.current_release || '未发布'}</span>
            <span>
              变量: {instanceEnvCount}
              {defaultEnvCount > 0 ? ` (+${defaultEnvCount}默认)` : ''} · 配置: {d.config_files?.length || 0}
            </span>
            {d.last_deployed_at && <span>上次部署: {formatTime(d.last_deployed_at)}</span>}
          </div>

          <div className="flex shrink-0 items-center gap-1">
            {d.process_mode !== 'static' && (
              <>
                <button
                  disabled={busyId === d.id}
                  onClick={() => control(d, 'start')}
                  className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-slate-700/80 bg-slate-800/80 text-emerald-400 hover:bg-slate-700"
                  title="启动"
                >
                  <Play className="h-3.5 w-3.5" />
                </button>
                <button
                  disabled={busyId === d.id}
                  onClick={() => control(d, 'restart')}
                  className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-slate-700/80 bg-slate-800/80 text-slate-200 hover:bg-slate-700"
                  title="重启"
                >
                  <RotateCw className={`h-3.5 w-3.5 ${busyId === d.id ? 'animate-spin' : ''}`} />
                </button>
                <button
                  disabled={busyId === d.id}
                  onClick={() => control(d, 'stop')}
                  className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-slate-700/80 bg-slate-800/80 text-rose-400 hover:bg-slate-700"
                  title="停止"
                >
                  <Square className="h-3.5 w-3.5" />
                </button>
                <span className="mx-1 h-4 w-px bg-slate-800" />
              </>
            )}
            <button
              onClick={() => openClone(d)}
              className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-slate-700/80 bg-slate-800/80 text-slate-400 hover:bg-slate-700 hover:text-indigo-300"
              title="克隆此实例配置（快速复制到其他机器或新实例端口）"
            >
              <CopyPlus className="h-3.5 w-3.5" />
            </button>
            <button
              onClick={() => openHistory(d)}
              className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-slate-700/80 bg-slate-800/80 text-slate-400 hover:bg-slate-700 hover:text-white"
              title="历史发布记录"
            >
              <History className="h-3.5 w-3.5" />
            </button>
            <button
              onClick={() => openEdit(d)}
              className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-slate-700/80 bg-slate-800/80 text-slate-400 hover:bg-slate-700 hover:text-white"
              title="编辑单机配置 / Docker / 环境变量"
            >
              <Edit2 className="h-3.5 w-3.5" />
            </button>
            <button
              onClick={() => remove(d)}
              className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-slate-700/80 bg-slate-800/80 text-slate-500 hover:border-rose-500/40 hover:bg-rose-500/10 hover:text-rose-400"
              title="解绑并可选卸载远端资源"
            >
              <Trash2 className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      </div>
    )
  }

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0 flex-1">
          <h1 className="text-xl font-semibold tracking-tight text-slate-100">部署实例矩阵</h1>
          <p className="mt-1 text-xs text-slate-400">
            支持一服务多机/多实例批量滚动发版、实例一键克隆、双层环境变量加密与 Docker 容器/Compose 部署
          </p>
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-2">
          <div className="inline-flex h-9 items-center rounded-lg border border-slate-700 bg-slate-900 p-0.5 text-xs">
            <button
              type="button"
              onClick={() => setViewMode('grouped')}
              className={`inline-flex h-full items-center gap-1.5 rounded-md px-2.5 font-medium transition ${
                viewMode === 'grouped' ? 'bg-indigo-600 text-white' : 'text-slate-400 hover:text-slate-200'
              }`}
            >
              <LayoutGrid className="h-3.5 w-3.5" /> 按服务分组
            </button>
            <button
              type="button"
              onClick={() => setViewMode('flat')}
              className={`inline-flex h-full items-center gap-1.5 rounded-md px-2.5 font-medium transition ${
                viewMode === 'flat' ? 'bg-indigo-600 text-white' : 'text-slate-400 hover:text-slate-200'
              }`}
            >
              <List className="h-3.5 w-3.5" /> 平铺列表
            </button>
          </div>
          <button
            disabled={projects.length === 0 || hosts.length === 0}
            onClick={() => openCreate(undefined, 'batch')}
            className="inline-flex h-9 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border border-indigo-500/40 bg-indigo-500/15 px-3 text-xs font-medium text-indigo-300 hover:bg-indigo-500/25 disabled:opacity-40"
          >
            <Layers className="h-3.5 w-3.5" /> 批量部署多实例
          </button>
          <button
            disabled={projects.length === 0 || hosts.length === 0}
            onClick={() => openCreate(undefined, 'single')}
            className="inline-flex h-9 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg bg-indigo-600 px-3.5 text-xs font-medium text-white shadow hover:bg-indigo-500 disabled:opacity-40"
          >
            <Plus className="h-4 w-4" /> 绑定服务到机器
          </button>
        </div>
      </div>

      {deployments.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="relative min-w-[240px] flex-1 max-w-md">
            <Search className="pointer-events-none absolute left-3 top-2.5 h-4 w-4 text-slate-500" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="搜索服务名、机器、实例标识或 Caddy 域名..."
              className="ui-input pl-9"
            />
          </div>
          <div className="flex flex-wrap items-center gap-1.5 text-xs">
            {[
              { id: 'all', label: `全部 (${deployments.length})` },
              { id: 'running', label: '运行中' },
              { id: 'abnormal', label: '已停止 / 异常' },
              { id: 'unreleased', label: '尚未发布' },
            ].map((s) => (
              <button
                key={s.id}
                type="button"
                onClick={() => setStatusFilter(s.id as any)}
                className={`rounded-lg px-2.5 py-1.5 font-medium transition ${
                  statusFilter === s.id ? 'bg-indigo-600 text-white' : 'bg-slate-900 text-slate-400 hover:text-slate-200'
                }`}
              >
                {s.label}
              </button>
            ))}
          </div>
        </div>
      )}

      {deployments.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-slate-800 bg-slate-900/40 p-12 text-center text-sm text-slate-400">
          {projects.length === 0 || hosts.length === 0
            ? '请先至少添加 1 台机器和 1 个服务模板，再来这里绑定部署实例。'
            : '还没有绑定任何部署实例，点击右上角「绑定服务到机器」或「批量部署多实例」将服务分发到目标服务器。'}
        </div>
      ) : filteredDeployments.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-slate-800 bg-slate-900/40 p-10 text-center text-xs text-slate-500">
          无匹配当前筛选条件的部署实例
        </div>
      ) : viewMode === 'flat' ? (
        <div className="grid grid-cols-1 gap-3.5">{filteredDeployments.map((d) => renderDeploymentCard(d, false))}</div>
      ) : (
        <div className="space-y-5">
          {groupedByProject.map((grp) => {
            const runningCount = grp.items.filter((x) => x.runtime_status === 'running').length
            const uniqueHosts = new Set(grp.items.map((x) => x.host_id)).size
            return (
              <div key={grp.project?.id || grp.projectName} className="rounded-2xl border border-slate-800 bg-slate-900/45 p-4 space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="flex flex-wrap items-center gap-2.5">
                    <span className="text-base font-semibold text-slate-100">{grp.projectName}</span>
                    {grp.project?.slug && (
                      <span className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[11px] text-slate-400">
                        {grp.project.slug}
                      </span>
                    )}
                    <span className="rounded-full bg-indigo-500/15 px-2.5 py-0.5 text-[11px] font-medium text-indigo-300">
                      {grp.items.length} 个实例 · {uniqueHosts} 台机器
                    </span>
                    <span
                      className={`rounded-full px-2.5 py-0.5 text-[11px] font-medium ${
                        runningCount === grp.items.length
                          ? 'bg-emerald-500/15 text-emerald-300'
                          : 'bg-amber-500/15 text-amber-300'
                      }`}
                    >
                      {runningCount}/{grp.items.length} 运行中
                    </span>
                  </div>
                  <div className="flex shrink-0 flex-wrap items-center gap-2">
                    {grp.project && (
                      <button
                        type="button"
                        onClick={() => openCreate(grp.project!.id, 'batch')}
                        className="inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded-lg border border-slate-700 bg-slate-800 px-2.5 text-xs font-medium text-slate-200 hover:bg-slate-700"
                      >
                        <Plus className="h-3.5 w-3.5 text-indigo-400" /> 扩容 / 新增实例
                      </button>
                    )}
                    {grp.project && grp.items.length > 0 && (
                      <button
                        type="button"
                        onClick={() => onOpenBatchDeploy(grp.project!, grp.items)}
                        className="inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded-lg bg-gradient-to-r from-indigo-600 to-violet-600 px-3 text-xs font-semibold text-white shadow hover:from-indigo-500 hover:to-violet-500"
                      >
                        <Layers className="h-3.5 w-3.5" /> 批量发版 ({grp.items.length} 实例)
                      </button>
                    )}
                  </div>
                </div>
                <div className="grid grid-cols-1 gap-3">{grp.items.map((d) => renderDeploymentCard(d, true))}</div>
              </div>
            )
          })}
        </div>
      )}

      {/* Deployment Config Modal */}
      {modalOpen && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-sm">
          <form onSubmit={save} className="flex max-h-[90vh] w-full max-w-3xl flex-col overflow-hidden rounded-xl border border-slate-700 bg-slate-900 shadow-2xl">
            <div className="flex shrink-0 items-center justify-between border-b border-slate-800 px-5 py-3.5">
              <span className="font-semibold text-slate-100">
                {editing ? '编辑部署实例配置' : createMode === 'batch' ? '批量创建多机 / 多实例部署' : '绑定服务到目标机器'}
              </span>
              <button type="button" onClick={() => setModalOpen(false)} className="text-slate-400 hover:text-white">
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5 text-xs">
              {editing ? (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-indigo-500/25 bg-indigo-500/10 px-3.5 py-2.5 text-indigo-200">
                  <div>
                    正在编辑：<span className="font-semibold">{editing.project_name}</span> →{' '}
                    <span className="font-semibold">{editing.host_name}</span> ({editing.host_address})
                  </div>
                  <button
                    type="button"
                    onClick={() => openClone(editing)}
                    className="inline-flex items-center gap-1 rounded-md bg-indigo-600/30 px-2 py-1 text-[11px] font-medium text-indigo-100 hover:bg-indigo-600/50"
                  >
                    <CopyPlus className="h-3 w-3" /> 克隆为新实例
                  </button>
                </div>
              ) : (
                <div className="space-y-3 rounded-xl border border-slate-800 bg-slate-950/60 p-3.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="font-medium text-slate-200">部署模式</span>
                    <div className="inline-flex rounded-lg border border-slate-700 bg-slate-900 p-0.5 text-[11px]">
                      <button
                        type="button"
                        onClick={() => setCreateMode('single')}
                        className={`rounded-md px-2.5 py-1 font-medium ${
                          createMode === 'single' ? 'bg-indigo-600 text-white' : 'text-slate-400 hover:text-slate-200'
                        }`}
                      >
                        单实例绑定
                      </button>
                      <button
                        type="button"
                        onClick={() => setCreateMode('batch')}
                        className={`rounded-md px-2.5 py-1 font-medium ${
                          createMode === 'batch' ? 'bg-indigo-600 text-white' : 'text-slate-400 hover:text-slate-200'
                        }`}
                      >
                        多机 / 多实例批量创建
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
                        <label className="ui-label">选择目标机器 *</label>
                        <select
                          required
                          value={form.host_id || ''}
                          onChange={(e) => onSelectHost(e.target.value)}
                          className="ui-select"
                        >
                          {hosts.map((h) => (
                            <option key={h.id} value={h.id}>
                              {h.name} ({h.host}
                              {h.jump_host_name ? ` · 经 ${h.jump_host_name}` : ''})
                            </option>
                          ))}
                        </select>
                      </div>
                    ) : (
                      <div className="grid grid-cols-2 gap-2.5">
                        <div>
                          <label className="ui-label">每台机器实例数</label>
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

                  {createMode === 'batch' && (
                    <div>
                      <label className="ui-label">勾选目标机器（可多选，共将创建 {batchHostIds.length * replicasPerHost} 个实例）</label>
                      <div className="flex flex-wrap gap-2">
                        {hosts.map((h) => {
                          const active = batchHostIds.includes(h.id)
                          return (
                            <button
                              type="button"
                              key={h.id}
                              onClick={() => toggleBatchHost(h.id)}
                              className={`flex items-center gap-2 rounded-lg border px-3 py-1.5 transition ${
                                active
                                  ? 'border-indigo-500 bg-indigo-500/20 text-indigo-200'
                                  : 'border-slate-700 bg-slate-900 text-slate-400 hover:text-slate-200'
                              }`}
                            >
                              <span
                                className={`h-2 w-2 rounded-full ${
                                  h.status === 'online' ? 'bg-emerald-400' : 'bg-slate-500'
                                }`}
                              />
                              <span className="font-medium">{h.name}</span>
                              <span className="font-mono text-[10px] opacity-70">{h.host}</span>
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
                <div className={createMode === 'single' ? '' : 'sm:col-span-2'}>
                  <label className="ui-label">远端部署目录 {createMode === 'batch' ? '(自动追加实例后缀)' : '*'}</label>
                  <input
                    required={createMode === 'single'}
                    value={form.remote_dir || ''}
                    onChange={(e) => setForm({ ...form, remote_dir: e.target.value })}
                    className="ui-input font-mono"
                  />
                </div>
                <div>
                  <label className="ui-label">进程托管模式</label>
                  <select
                    value={form.process_mode || 'systemd'}
                    onChange={(e) => setForm({ ...form, process_mode: e.target.value as any })}
                    className="ui-select"
                  >
                    <option value="systemd">systemd 自动托管（开机自启）</option>
                    <option value="docker">Docker 容器 / Compose</option>
                    <option value="static">前端纯静态（配合 Caddy）</option>
                    <option value="legacy">纳管存量服务（自定义命令）</option>
                  </select>
                </div>
                <div>
                  <label className="ui-label">运行用户</label>
                  <input
                    value={form.run_user || ''}
                    onChange={(e) => setForm({ ...form, run_user: e.target.value })}
                    className="ui-input font-mono"
                  />
                </div>
              </div>

              {form.process_mode === 'systemd' && (
                <div className="grid grid-cols-12 items-end gap-3 rounded-xl border border-slate-800 bg-slate-950/60 p-3.5">
                  <div className="col-span-4">
                    <label className="ui-label">systemd 服务名</label>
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
                  <label className="col-span-3 flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 text-slate-200">
                    <input
                      type="checkbox"
                      checked={form.auto_start ?? true}
                      onChange={(e) => setForm({ ...form, auto_start: e.target.checked })}
                      className="accent-emerald-500"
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

              {form.process_mode === 'legacy' && (
                <div className="space-y-2.5 rounded-xl border border-amber-500/30 bg-amber-500/5 p-3.5">
                  <div className="font-medium text-amber-300">存量老服务纳管命令（巡检大盘与一键拉起将调用这些命令）</div>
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
              <div className="grid grid-cols-12 items-end gap-3 rounded-xl border border-slate-800 bg-slate-950/60 p-3.5">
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

              {/* Isolated Per-host Config Files */}
              <div className="space-y-2.5 rounded-xl border border-slate-800 bg-slate-950/60 p-3.5">
                <div className="flex items-center justify-between">
                  <span className="flex items-center gap-1.5 font-medium text-slate-200">
                    <FileCode2 className="h-3.5 w-3.5 text-indigo-400" />
                    单机独立配置文件（加密落盘，写入 shared/&lt;路径&gt; 并自动软链进版本目录）
                  </span>
                  <button
                    type="button"
                    onClick={() =>
                      setForm({ ...form, config_files: [...(form.config_files || []), { path: 'config.yaml', content: '' }] })
                    }
                    className="inline-flex h-7 items-center gap-1 rounded-md border border-slate-700 bg-slate-800 px-2 text-[11px] text-slate-200 hover:bg-slate-700"
                  >
                    <Plus className="h-3 w-3" /> 添加配置文件
                  </button>
                </div>
                {(form.config_files || []).map((cf, i) => (
                  <div key={i} className="space-y-1.5 rounded-lg border border-slate-800 bg-slate-900/70 p-2.5">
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
                        className="p-1 text-slate-500 hover:text-rose-400"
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
                      className="ui-textarea font-mono text-[11px]"
                    />
                  </div>
                ))}
              </div>
            </div>

            <div className="flex shrink-0 justify-end gap-2 border-t border-slate-800 bg-slate-950/60 px-5 py-3">
              <button type="button" onClick={() => setModalOpen(false)} className="inline-flex h-9 items-center rounded-lg px-3.5 text-xs text-slate-400 hover:bg-slate-800">
                取消
              </button>
              <button
                type="submit"
                disabled={saving}
                className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-indigo-600 px-4 text-xs font-medium text-white hover:bg-indigo-500 disabled:opacity-50"
              >
                {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
                {editing ? '保存配置' : createMode === 'batch' ? `批量创建 (${batchHostIds.length * replicasPerHost} 实例)` : '创建部署实例'}
              </button>
            </div>
          </form>
        </div>
      )}

      {/* Release Audit History Modal */}
      {historyDep && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-sm">
          <div className="flex max-h-[82vh] w-full max-w-3xl flex-col overflow-hidden rounded-xl border border-slate-700 bg-slate-900 shadow-2xl">
            <div className="flex shrink-0 items-center justify-between border-b border-slate-800 px-5 py-3.5">
              <span className="font-semibold text-slate-100">
                发版历史记录 · {historyDep.project_name} @ {historyDep.host_name}
                {historyDep.instance_name ? ` (${historyDep.instance_name})` : ''}
              </span>
              <button onClick={() => setHistoryDep(null)} className="text-slate-400 hover:text-white">
                <X className="h-4 w-4" />
              </button>
            </div>
            <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-5">
              {releases.length === 0 ? (
                <div className="py-8 text-center text-xs text-slate-500">暂无发布记录</div>
              ) : (
                releases.map((r) => (
                  <details key={r.id} className="rounded-lg border border-slate-800 bg-slate-950/70">
                    <summary className="flex cursor-pointer items-center justify-between px-3.5 py-2.5 text-xs">
                      <div className="flex items-center gap-2 font-mono">
                        <span
                          className={`rounded px-1.5 py-0.5 text-[10px] ${
                            r.status === 'success'
                              ? 'bg-emerald-500/20 text-emerald-300'
                              : r.status === 'failed'
                              ? 'bg-rose-500/20 text-rose-300'
                              : 'bg-amber-500/20 text-amber-300'
                          }`}
                        >
                          {r.status}
                        </span>
                        <span className="text-slate-200">{r.version}</span>
                        <span className="text-slate-500">({r.action})</span>
                      </div>
                      <span className="text-slate-500">{formatTime(r.started_at)}</span>
                    </summary>
                    <pre className="max-h-60 overflow-auto border-t border-slate-800 bg-[#070a12] p-3 font-mono text-[11px] text-slate-300">
                      {r.log_output || '(无日志)'}
                    </pre>
                  </details>
                ))
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
