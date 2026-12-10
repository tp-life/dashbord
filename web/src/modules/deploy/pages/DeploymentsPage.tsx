import { useEffect, useMemo, useState } from 'react'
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
  SquareTerminal,
  Trash2,
  X,
  Zap,
} from 'lucide-react'
import { api, formatTime, getCaddyFileKey, getCaddyLiveUrl } from '../../../api'
import type { ConfirmState } from '../../../components/ConfirmModal'
import { defaultDockerConfig, DockerConfigFields } from '../components/DockerConfigFields'
import { EnvVarsEditor } from '../../../components/EnvVarsEditor'
import { useEscape } from '../../../hooks/useEscape'
import { useFormGuard } from '../../../hooks/useFormGuard'
import { StatusBadge } from './OverviewPage'
import type { Deployment, Host, Project, Release } from '../../../types'
import { Card, EmptyState, PageHeader, Pill, RowMenu, SearchField, Segmented, StatusDot, Tag, Toolbar } from '../../../ui/kit'
import { ModalShell } from '../../../ui/modal'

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
  /** Instance to scroll to and highlight (from a jump on another page); seq re-triggers. */
  focusId?: string
  focusSeq?: number
  onOpenProject: (projectId: string) => void
  onOpenTerminal: (d: Deployment) => void
  /** Only this project's instances (embedded in the project's 部署 tab). */
  projectId?: string
  /** Show only the instances on this machine (from 机器); seq re-triggers. */
  hostFilter?: { hostId: string; seq: number } | null
  /** Opens a machine on the 机器 page. */
  onOpenHost?: (hostId: string) => void
  /** Opens QuickDeployModal for direct local binary / dist folder deployment. */
  onOpenQuickDeploy?: () => void
}

export function DeploymentsPage({
  deployments: allDeployments,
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
  focusId,
  focusSeq,
  onOpenProject,
  onOpenTerminal,
  projectId,
  hostFilter,
  onOpenHost,
  onOpenQuickDeploy,
}: Props) {
  const scoped = Boolean(projectId)
  const deployments = useMemo(() => (projectId ? allDeployments.filter((d) => d.project_id === projectId) : allDeployments), [allDeployments, projectId])
  const [highlight, setHighlight] = useState<string | null>(null)
  const [viewMode, setViewMode] = useState<'grouped' | 'host' | 'flat'>('grouped')
  const [hostId, setHostId] = useState<string | null>(null)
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

  const depForm = useFormGuard(modalOpen, () => setModalOpen(false), modalOpen && !saving)
  useEscape(Boolean(historyDep), () => setHistoryDep(null))

  // Jumped here from another page: clear filters so the instance is listed, then scroll to it.
  useEffect(() => {
    if (!focusId) return
    setSearch('')
    setStatusFilter('all')
    setHighlight(focusId)
    const raf = requestAnimationFrame(() => document.getElementById(`dep-${focusId}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' }))
    const t = setTimeout(() => setHighlight(null), 2500)
    return () => {
      cancelAnimationFrame(raf)
      clearTimeout(t)
    }
  }, [focusId, focusSeq])

  // Jumped here from a machine: show only its instances.
  useEffect(() => {
    if (!hostFilter) return
    setHostId(hostFilter.hostId)
    setSearch('')
    setStatusFilter('all')
  }, [hostFilter])
  const filterHost = hostId ? hosts.find((h) => h.id === hostId) : undefined

  const hostLink = (d: Deployment, className: string) =>
    onOpenHost ? (
      <button type="button" onClick={() => onOpenHost(d.host_id)} title="在「机器」中查看" className={`${className} text-left hover:text-primary hover:underline`}>
        {d.host_name}
      </button>
    ) : (
      <span className={className}>{d.host_name}</span>
    )

  const projectLink = (projectId: string, children: React.ReactNode, className = 'font-medium text-ink') => (
    <button type="button" onClick={() => onOpenProject(projectId)} title="打开项目的部署页" className={`${className} text-left hover:text-primary hover:underline`}>
      {children}
    </button>
  )

  const projectById = useMemo(() => {
    const m = new Map<string, Project>()
    for (const p of projects) m.set(p.id, p)
    return m
  }, [projects])

  const filteredDeployments = useMemo(() => {
    const q = search.trim().toLowerCase()
    return deployments.filter((d) => {
      if (hostId && d.host_id !== hostId) return false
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
  }, [deployments, search, statusFilter, hostId])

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

  const groupedByHost = useMemo(() => {
    const map = new Map<string, { host?: Host; hostName: string; items: Deployment[] }>()
    for (const d of filteredDeployments) {
      const g = map.get(d.host_id)
      if (g) g.items.push(d)
      else map.set(d.host_id, { host: hosts.find((h) => h.id === d.host_id), hostName: d.host_name || '未知机器', items: [d] })
    }
    return Array.from(map.values()).sort((a, b) => a.hostName.localeCompare(b.hostName))
  }, [filteredDeployments, hosts])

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
            : `同时停止并卸载远端系统服务 systemd / launchd (${d.service_name})`,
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
      scene: 'deploy',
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

  /** showProject: service name above the machine; byHost: service only (rows grouped by machine). */
  const renderDeploymentRow = (d: Deployment, showProject: boolean, byHost = false) => {
    const proj = projectById.get(d.project_id)
    const defaultEnvCount = proj?.default_env_vars?.length || 0
    const instanceEnvCount = d.env_vars?.length || 0
    const liveUrl = getCaddyLiveUrl(d)
    const busy = busyId === d.id
    const mode = d.process_mode === 'docker' ? `docker · ${d.docker_config?.deploy_mode || 'dockerfile'}` : d.process_mode
    return (
      <tr key={d.id} id={`dep-${d.id}`} className={highlight === d.id ? '!bg-tone-info-soft transition-colors' : 'transition-colors'}>
        <td className="w-28">
          <StatusBadge status={d.runtime_status} />
        </td>
        <td>
          {(showProject || byHost) && <div>{projectLink(d.project_id, d.project_name)}</div>}
          {!byHost && (
            <div className="flex flex-wrap items-center gap-1.5">
              {hostLink(d, showProject ? 'text-body' : 'font-medium text-ink')}
              <span className="font-mono text-[12px] text-muted">{d.host_address}</span>
            </div>
          )}
          <div className="mt-1 flex flex-wrap items-center gap-1">
            {d.instance_name && (
              <button type="button" onClick={() => onOpenProject(d.project_id)} title="打开项目的部署页">
                <Tag mono>{d.instance_name}</Tag>
              </button>
            )}
            <Tag mono>
              {d.process_mode === 'docker' && <Container className="h-2.5 w-2.5" />}
              {mode}
            </Tag>
            {d.auto_start && d.process_mode === 'systemd' && <Tag>开机自启</Tag>}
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
          <div className="font-mono text-[12px] text-body">{d.current_release || <span className="font-sans text-muted">未发布</span>}</div>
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
          <div className="flex items-center justify-end gap-1">
            {d.process_mode !== 'legacy' && (
              <button type="button" onClick={() => onOpenDeploy(d, true)} className="ui-btn ui-btn-primary h-8" title="直接开始构建并全量重新上传部署（自动跳过忽略目录）">
                <Zap className="h-3.5 w-3.5" /> 发版
              </button>
            )}
            <button type="button" onClick={() => onOpenDeploy(d, false)} className="ui-btn h-8">
              <Rocket className="h-3.5 w-3.5" /> 产物 / 回滚
            </button>
            <button type="button" aria-label="SSH" title={`SSH 到 ${d.host_name}，进入 ${d.remote_dir}`} onClick={() => onOpenTerminal(d)} className="ui-icon-btn">
              <SquareTerminal className="h-4 w-4" />
            </button>
            <button type="button" aria-label="日志" title="日志" onClick={() => onOpenLogs(d)} className="ui-icon-btn">
              <ScrollText className="h-4 w-4" />
            </button>
            <RowMenu
              items={[
                { label: `环境变量${defaultEnvCount + instanceEnvCount ? `（${defaultEnvCount + instanceEnvCount}）` : ''}`, icon: KeyRound, onClick: () => onOpenEnv(d, proj) },
                { label: 'Caddy 反代', icon: Globe, onClick: () => onOpenCaddy(d) },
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
            <th>{byHost ? '服务' : showProject ? '服务 / 机器' : '机器'}</th>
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
      {scoped ? (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 className="text-[15px] font-semibold text-ink">部署实例</h3>
            <p className="mt-0.5 text-[12px] text-muted">
              {deployments.length > 0
                ? `${deployments.length} 个实例，${deployments.filter((d) => d.runtime_status === 'running').length} 个运行中`
                : '把这个项目绑定到机器即可发版，可一次部署多台机器、多个实例。'}
            </p>
          </div>
          <div className="flex items-center gap-2">
            <button disabled={projects.length === 0 || hosts.length === 0} onClick={() => openCreate(projectId, 'batch')} className="ui-btn h-8">
              <Layers className="h-4 w-4" /> 批量部署
            </button>
            <button disabled={projects.length === 0 || hosts.length === 0} onClick={() => openCreate(projectId, 'single')} className="ui-btn ui-btn-primary h-8">
              <Plus className="h-4 w-4" /> 部署到机器
            </button>
          </div>
        </div>
      ) : (
      <PageHeader
          title="部署实例"
          description="一个服务可部署到多台机器、多个实例，支持批量滚动发版、实例克隆、两层加密环境变量与 Docker / Compose。"
          meta={
            deployments.length > 0 && (
              <>
                <span>
                  <span className="font-medium text-ink">{deployments.length}</span> 个实例
                </span>
                <span>
                  <span className="font-medium text-tone-ok">{deployments.filter((d) => d.runtime_status === 'running').length}</span> 运行中
                </span>
              </>
            )
          }
          actions={
            <>
              {onOpenQuickDeploy && (
                <button disabled={hosts.length === 0} onClick={onOpenQuickDeploy} className="ui-btn ui-btn-lg" title="无需 Git，直接选择本地二进制文件或 dist 目录部署到服务器">
                  <Zap className="h-4 w-4" /> 本地快速部署
                </button>
              )}
              <button disabled={projects.length === 0 || hosts.length === 0} onClick={() => openCreate(projectId, 'batch')} className="ui-btn ui-btn-lg">
                <Layers className="h-4 w-4" /> 批量部署
              </button>
              <button disabled={projects.length === 0 || hosts.length === 0} onClick={() => openCreate(projectId, 'single')} className="ui-btn ui-btn-primary ui-btn-lg">
                <Plus className="h-4 w-4" /> 绑定服务到机器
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
                { value: 'host', label: '按机器分组' },
                { value: 'flat', label: '平铺列表' },
              ]}
            />
          }
        >
          <SearchField value={search} onChange={setSearch} placeholder="搜索服务、机器、实例或域名" />
          {hostId && (
            <button type="button" className="ui-btn h-8" onClick={() => setHostId(null)} title="显示所有机器的实例">
              机器：{filterHost?.name || '未知'}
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
            hosts.length === 0
              ? '请先在「机器」中添加至少 1 台机器，再来这里绑定部署实例。'
              : projects.length === 0
              ? '可以直接选择本地二进制文件或编译后的 dist 目录快速部署（无需 Git），也可以在项目中配置部署。'
              : '把项目绑定到目标机器即可发版；也可以直接快速部署本地二进制 / dist 目录或批量部署多台机器。'
          }
          action={
            hosts.length > 0 && (
              <div className="flex flex-wrap items-center justify-center gap-2">
                {onOpenQuickDeploy && !scoped && (
                  <button type="button" onClick={onOpenQuickDeploy} className="ui-btn ui-btn-primary">
                    <Zap className="h-4 w-4" /> 本地快速部署
                  </button>
                )}
                {projects.length > 0 && (
                  <button type="button" onClick={() => openCreate(projectId, 'single')} className={onOpenQuickDeploy && !scoped ? 'ui-btn' : 'ui-btn ui-btn-primary'}>
                    <Plus className="h-4 w-4" /> {scoped ? '部署到机器' : '绑定服务到机器'}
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
            const running = grp.items.filter((x) => x.runtime_status === 'running').length
            const services = new Set(grp.items.map((x) => x.project_id)).size
            const tone = grp.host?.status === 'online' ? 'ok' : grp.host?.status === 'offline' ? 'error' : 'neutral'
            return (
              <Card
                key={grp.host?.id || grp.hostName}
                flush
                title={
                  <span className="flex flex-wrap items-center gap-2">
                    <StatusDot tone={tone} live={tone === 'ok'} />
                    {grp.host && onOpenHost ? (
                      <button type="button" className="text-ink hover:text-primary hover:underline" onClick={() => onOpenHost(grp.host!.id)} title="在「机器」中查看">
                        {grp.hostName}
                      </button>
                    ) : (
                      grp.hostName
                    )}
                    {grp.host && <span className="font-mono text-[12px] font-normal text-muted">{grp.host.host}</span>}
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
            const runningCount = grp.items.filter((x) => x.runtime_status === 'running').length
            const uniqueHosts = new Set(grp.items.map((x) => x.host_id)).size
            return (
              <Card
                key={grp.project?.id || grp.projectName}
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
                description={`${grp.items.length} 个实例 · ${uniqueHosts} 台机器`}
                actions={
                  <>
                    {grp.project && (
                      <button type="button" onClick={() => openCreate(grp.project!.id, 'batch')} className="ui-btn">
                        <Plus className="h-3.5 w-3.5" /> 扩容 / 新增实例
                      </button>
                    )}
                    {grp.project && grp.items.length > 0 && (
                      <button type="button" onClick={() => onOpenBatchDeploy(grp.project!, grp.items)} className="ui-btn ui-btn-primary">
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
                {editing ? '编辑部署实例配置' : createMode === 'batch' ? '批量创建多机 / 多实例部署' : '绑定服务到目标机器'}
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
                    <option value="systemd">系统服务托管（Linux: systemd / macOS: launchd，开机自启）</option>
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
                {editing ? '保存配置' : createMode === 'batch' ? `批量创建 (${batchHostIds.length * replicasPerHost} 实例)` : '创建部署实例'}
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
              {releases.length === 0 ? (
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
                          {r.status}
                        </span>
                        <span className="text-ink">{r.version}</span>
                        <span className="text-muted">({r.action})</span>
                      </div>
                      <span className="text-muted">{formatTime(r.started_at)}</span>
                    </summary>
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
