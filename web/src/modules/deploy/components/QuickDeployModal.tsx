import { useEffect, useState } from 'react'
import { Cloud, Container, FolderOpen, Globe, HardDrive, Loader2, Plus, Rocket, Server, Sparkles, Trash2, X, Zap } from 'lucide-react'
import { api } from '../../../api'
import { useFormGuard } from '../../../hooks/useFormGuard'
import { CAP, useCapability, useHostLabel } from '../../../shell/features'
import { defaultDockerConfig, DockerConfigFields } from './DockerConfigFields'
import { EnvVarsEditor } from '../../../components/EnvVarsEditor'
import { FolderPickerModal } from './FolderPickerModal'
import { IgnorePatternsEditor } from './IgnorePatternsEditor'
import { normalizeSharedPaths, SharedPathsEditor } from './SharedDirsEditor'
import { isLocalHost, LOCAL_HOST_ID, type ArtifactMapping, type CloudflareConfig, type CloudflareUpsertResult, type Deployment, type DockerConfig, type EnvVar, type Host, type Project, type SharedPathRule } from '../../../types'
import { ModalShell } from '../../../ui/modal'

interface DetectedProject {
  name: string
  slug: string
  service_type: 'binary' | 'frontend' | 'script' | 'docker'
  framework: string
  build_command: string
  artifact_mappings: ArtifactMapping[]
  default_exec_start: string
  post_extract_cmd: string
  default_remote_dir: string
  default_docker_config?: DockerConfig
  has_dockerfile?: boolean
  has_compose_file?: string
  suggest_caddy: boolean
  suggest_port: string
  notes: string
}

interface Props {
  open: boolean
  hosts: Host[]
  cfConfig: CloudflareConfig | null
  onClose: () => void
  onDeployed: (dep: Deployment) => void
  onBatchDeployed?: (proj: Project, deps: Deployment[]) => void
  onNotify: (msg: string, isError?: boolean) => void
}

export function QuickDeployModal({ open, hosts, cfConfig, onClose, onDeployed, onBatchDeployed, onNotify }: Props) {
  const localCap = useCapability(CAP.localServices)
  const { label: localHostLabel } = useHostLabel()
  const canDeployLocal = localCap.available

  const [localDir, setLocalDir] = useState('')
  const [pickerOpen, setPickerOpen] = useState(false)
  const [mappingPickerIdx, setMappingPickerIdx] = useState<number | null>(null)
  const [showMappings, setShowMappings] = useState(false)
  const [ignorePickerOpen, setIgnorePickerOpen] = useState(false)
  const [sharedPickerOpen, setSharedPickerOpen] = useState(false)
  const [detecting, setDetecting] = useState(false)
  const [lastDetectedPath, setLastDetectedPath] = useState('')
  const [detected, setDetected] = useState<DetectedProject | null>(null)

  const [name, setName] = useState('')
  const [serviceType, setServiceType] = useState<'binary' | 'frontend' | 'script' | 'docker'>('binary')
  const [localProcessMode, setLocalProcessMode] = useState<'process' | 'systemd'>('process')
  const [buildCommand, setBuildCommand] = useState('')
  const [skipBuild, setSkipBuild] = useState(false)
  const [mappings, setMappings] = useState<ArtifactMapping[]>([])
  const [ignorePatterns, setIgnorePatterns] = useState<string[]>(['.git', 'node_modules', '.venv', '__pycache__', '.DS_Store'])
  const [sharedPaths, setSharedPaths] = useState<SharedPathRule[]>([])
  const [execStart, setExecStart] = useState('')
  const [postExtractCmd, setPostExtractCmd] = useState('')
  const [remoteDir, setRemoteDir] = useState('')
  const [dockerConfig, setDockerConfig] = useState<DockerConfig>(defaultDockerConfig())
  const [selectedHostIds, setSelectedHostIds] = useState<string[]>([])
  const [replicasPerHost, setReplicasPerHost] = useState(1)

  // Optional 1-screen Caddy & Health Check & Cloudflare DNS
  const [enableCaddy, setEnableCaddy] = useState(false)
  const [caddyMode, setCaddyMode] = useState<'domain' | 'domain_http' | 'domain_custom_https' | 'port' | 'internal_tls'>('domain')
  const [caddyAddr, setCaddyAddr] = useState('')
  const [staticPrefix, setStaticPrefix] = useState('/')
  const [staticSub, setStaticSub] = useState('')
  const [staticRoot, setStaticRoot] = useState('')
  const [spaFallback, setSpaFallback] = useState(true)
  const [browseFiles, setBrowseFiles] = useState(false)
  const [frontendApiPath, setFrontendApiPath] = useState('/api/*')
  const [frontendApiTarget, setFrontendApiTarget] = useState('')
  const [frontendApiStrip, setFrontendApiStrip] = useState(false)
  const [syncCFDNS, setSyncCFDNS] = useState(false)
  const [cfProxied, setCFProxied] = useState(false)
  const [backendPort, setBackendPort] = useState('8080')
  const [enableHealth, setEnableHealth] = useState(true)
  const [envVars, setEnvVars] = useState<EnvVar[]>([])
  const [submitting, setSubmitting] = useState(false)

  const form = useFormGuard(
    open,
    onClose,
    open && !pickerOpen && mappingPickerIdx === null && !ignorePickerOpen && !sharedPickerOpen && !submitting,
  )

  useEffect(() => {
    if (!open) return
    setLocalDir('')
    setLastDetectedPath('')
    setDetected(null)
    setShowMappings(false)
    setMappingPickerIdx(null)
    setName('')
    setServiceType('binary')
    setLocalProcessMode('process')
    setBuildCommand('')
    setSkipBuild(false)
    setMappings([])
    setIgnorePatterns(['.git', 'node_modules', '.venv', '__pycache__', '.DS_Store'])
    setSharedPaths([])
    setExecStart('')
    setPostExtractCmd('')
    setRemoteDir('')
    setDockerConfig(defaultDockerConfig())
    setEnableCaddy(false)
    setCaddyMode('domain')
    setCaddyAddr('')
    setStaticPrefix('/')
    setStaticSub('')
    setStaticRoot('')
    setSpaFallback(true)
    setBrowseFiles(false)
    setFrontendApiPath('/api/*')
    setFrontendApiTarget('')
    setFrontendApiStrip(false)
    setSyncCFDNS(false)
    setCFProxied(Boolean(cfConfig?.default_proxied))
    setBackendPort('8080')
    setEnvVars([])
    setReplicasPerHost(1)
    setSelectedHostIds(hosts.length > 0 ? [hosts[0].id] : canDeployLocal ? [LOCAL_HOST_ID] : [])
  }, [open, hosts, canDeployLocal, cfConfig?.default_proxied])

  const onlyLocalSelected = selectedHostIds.length > 0 && selectedHostIds.every(isLocalHost)

  const detectFolder = async (dirPath: string) => {
    const trimmed = dirPath.trim()
    setLocalDir(trimmed)
    if (!trimmed) return
    setDetecting(true)
    try {
      const res = await api<DetectedProject>('/api/fs/detect-project', {
        method: 'POST',
        body: JSON.stringify({ path: trimmed }),
      })
      setLastDetectedPath(trimmed)
      setDetected(res)
      setName(res.name)
      setServiceType(res.service_type)
      setBuildCommand(res.build_command || '')
      setSkipBuild(!res.build_command)
      setMappings(res.artifact_mappings || [{ source: '.', target: '.', executable: false }])
      setExecStart(res.default_exec_start || '')
      setPostExtractCmd(res.post_extract_cmd || '')
      const defaultOptDir = res.default_remote_dir || `/opt/dashbord/apps/${res.slug}`
      setRemoteDir(onlyLocalSelected && defaultOptDir === `/opt/dashbord/apps/${res.slug}` ? `~/.dashbord/apps/${res.slug}` : defaultOptDir)
      setDockerConfig({ ...defaultDockerConfig(), ...(res.default_docker_config || {}) })
      setBackendPort(res.suggest_port || '8080')
      setEnableCaddy(res.service_type === 'frontend')
      if (res.service_type === 'frontend' && onlyLocalSelected && !caddyAddr.trim()) {
        setCaddyMode('port')
        setCaddyAddr(`:${res.suggest_port || '8080'}`)
      }
      setEnableHealth(res.service_type !== 'frontend')
    } catch (e: any) {
      onNotify('自动识别路径失败: ' + e.message, true)
    } finally {
      setDetecting(false)
    }
  }

  const switchToDetectedDocker = () => {
    setServiceType('docker')
    setSkipBuild(true)
    setMappings([{ source: '.', target: '.', executable: false }])
    setDockerConfig((prev) => ({
      ...defaultDockerConfig(),
      ...prev,
      deploy_mode: detected?.has_compose_file ? 'compose' : 'dockerfile',
      compose_file: detected?.has_compose_file || prev.compose_file || 'docker-compose.yml',
      dockerfile: 'Dockerfile',
      ports: prev.ports?.length ? prev.ports : backendPort ? [`127.0.0.1:${backendPort}:${backendPort}`] : [],
    }))
  }

  const toggleHost = (id: string) => {
    setSelectedHostIds((prev) => {
      const next = prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]
      const nextOnlyLocal = next.length > 0 && next.every(isLocalHost)
      const slug =
        detected?.slug ||
        name
          .trim()
          .toLowerCase()
          .replace(/[^a-z0-9]+/g, '-')
          .replace(/^-|-$/g, '') ||
        'app'
      setRemoteDir((cur) => {
        if (nextOnlyLocal && (!cur || cur === `/opt/dashbord/apps/${slug}`)) return `~/.dashbord/apps/${slug}`
        if (!nextOnlyLocal && cur === `~/.dashbord/apps/${slug}`) return `/opt/dashbord/apps/${slug}`
        return cur
      })
      return next
    })
  }

  const isDockerImageMode = serviceType === 'docker' && dockerConfig.deploy_mode === 'image'
  const totalInstances = selectedHostIds.length * replicasPerHost

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!isDockerImageMode && !localDir.trim()) {
      onNotify('请先选择本机项目目录或文件（或在 Docker 镜像模式下填写镜像地址）', true)
      return
    }
    if (isDockerImageMode && !dockerConfig.image.trim()) {
      onNotify('Docker 镜像模式必须填写镜像地址', true)
      return
    }
    if (selectedHostIds.length === 0) {
      onNotify('请至少选择一个部署目标（本机或远程服务器）', true)
      return
    }
    const isDomainCaddy = caddyMode === 'domain' || caddyMode === 'domain_http' || caddyMode === 'domain_custom_https'
    if (enableCaddy && isDomainCaddy && !caddyAddr.trim()) {
      onNotify('已勾选 Caddy 域名模式，请填写监听域名（或切换为内网/纯端口模式）', true)
      return
    }
    setSubmitting(true)
    try {
      const cleanedEnv = envVars.filter((kv) => kv.key.trim() !== '')
      const slugBase =
        name
          .trim()
          .toLowerCase()
          .replace(/[^a-z0-9]+/g, '-')
          .replace(/^-|-$/g, '') || 'app'

      // 0. Optional Cloudflare DNS auto-upsert BEFORE creating project/deployment (only when explicitly enabled by user)
      const cleanDomain = caddyAddr
        .trim()
        .replace(/^https?:\/\//, '')
        .replace(/\/.*$/, '')
        .replace(/:\d+$/, '')
      const cfTargetHostId = selectedHostIds.find((id) => !isLocalHost(id))
      if (enableCaddy && isDomainCaddy && syncCFDNS && cfConfig?.configured && cleanDomain && cfTargetHostId) {
        const dnsRes = await api<CloudflareUpsertResult>('/api/cloudflare/records/upsert', {
          method: 'POST',
          body: JSON.stringify({
            domain: cleanDomain,
            host_id: cfTargetHostId,
            use_jump_ip: true,
            proxied: cfProxied,
            comment: `Dashbord QuickDeploy (${name.trim() || slugBase})`,
          }),
        })
        onNotify(
          `Cloudflare DNS ${dnsRes.action === 'created' ? '已新建' : '已更新'}: ${dnsRes.record.name} → ${dnsRes.record.content}`,
        )
      }

      const fallbackDir = onlyLocalSelected ? `~/.dashbord/apps/${slugBase}` : `/opt/dashbord/apps/${slugBase}`

      // 1. Create Project Template (including service-level DefaultEnvVars & DefaultDockerConfig)
      const proj = await api<Project>('/api/projects', {
        method: 'POST',
        body: JSON.stringify({
          name: name.trim() || slugBase,
          slug: slugBase,
          service_type: serviceType,
          description: detected?.framework || (serviceType === 'docker' ? `Docker (${dockerConfig.deploy_mode})` : ''),
          local_dir: isDockerImageMode ? '' : localDir.trim(),
          build_command: skipBuild || serviceType === 'docker' ? '' : buildCommand,
          artifact_mappings: isDockerImageMode
            ? []
            : mappings.length > 0
              ? mappings
              : [{ source: '.', target: '.', executable: false }],
          ignore_patterns: ignorePatterns.map((s) => s.trim()).filter(Boolean),
          shared_paths: normalizeSharedPaths(sharedPaths),
          default_remote_dir: remoteDir.trim() || fallbackDir,
          default_exec_start: serviceType === 'docker' ? '' : execStart.trim(),
          post_extract_cmd: postExtractCmd.trim(),
          keep_releases: 5,
          default_env_vars: cleanedEnv,
          default_docker_config: serviceType === 'docker' ? dockerConfig : defaultDockerConfig(),
        }),
      })

      // 2. Bind Deployment(s) for each selected host (and replicasPerHost)
      const isFrontend = serviceType === 'frontend'
      const isDocker = serviceType === 'docker'
      const processMode: Deployment['process_mode'] = isFrontend
        ? 'static'
        : isDocker
          ? 'docker'
          : onlyLocalSelected
            ? localProcessMode
            : 'systemd'

      const frontendUpstreams =
        isFrontend && frontendApiTarget.trim()
          ? [{ path: frontendApiPath.trim() || '/api/*', target: frontendApiTarget.trim(), strip_prefix: frontendApiStrip }]
          : []

      const cleanedSharedPaths = normalizeSharedPaths(sharedPaths)
      const templateDep: Partial<Deployment> = {
        remote_dir: remoteDir.trim() || proj.default_remote_dir,
        process_mode: processMode,
        service_name: `dashbord-${proj.slug}`,
        exec_start: isFrontend || isDocker ? '' : execStart.trim(),
        auto_start: true,
        env_vars: [],
        config_files: [],
        shared_paths: cleanedSharedPaths,
        shared_dirs: cleanedSharedPaths.filter((r) => r.mode === 'seed_once').map((r) => r.path),
        docker_config: isDocker ? dockerConfig : defaultDockerConfig(),
        health_check_type: !isFrontend && enableHealth && backendPort ? 'tcp' : 'none',
        health_check_target: !isFrontend && enableHealth && backendPort ? `127.0.0.1:${backendPort}` : '',
        health_check_timeout: 15,
        caddy_enabled: enableCaddy,
        caddy_config: {
          mode: caddyMode,
          listen_addr: caddyAddr.trim() || (caddyMode === 'port' ? ':8080' : ''),
          serve_static: isFrontend,
          static_root: isFrontend ? staticRoot.trim() : '',
          static_sub: isFrontend ? staticSub.trim() : '',
          static_prefix: isFrontend ? staticPrefix.trim() || '/' : '/',
          spa_fallback: isFrontend ? spaFallback : true,
          browse_files: isFrontend ? browseFiles : false,
          upstreams: isFrontend
            ? frontendUpstreams
            : backendPort
              ? [{ path: '/', target: `127.0.0.1:${backendPort}`, strip_prefix: false }]
              : [],
          use_raw: false,
          raw_snippet: '',
        },
      }

      let createdDeps: Deployment[] = []
      if (totalInstances > 1) {
        createdDeps = await api<Deployment[]>('/api/deployments/batch', {
          method: 'POST',
          body: JSON.stringify({
            project_id: proj.id,
            host_ids: selectedHostIds,
            replicas_per_host: replicasPerHost,
            instance_prefix: replicasPerHost > 1 ? 'node' : '',
            template: templateDep,
          }),
        })
      } else {
        const targetId = selectedHostIds[0]
        const h = hosts.find((x) => x.id === targetId)
        const dep = await api<Deployment>('/api/deployments', {
          method: 'POST',
          body: JSON.stringify({
            ...templateDep,
            project_id: proj.id,
            host_id: targetId,
            run_user: isLocalHost(targetId) ? '' : h?.username || 'ubuntu',
          }),
        })
        createdDeps = [dep]
      }

      onNotify(`已创建「${proj.name}」并生成 ${createdDeps.length} 个部署实例，正在启动部署...`)
      onClose()
      if (createdDeps.length > 1 && onBatchDeployed) {
        onBatchDeployed(proj, createdDeps)
      } else if (createdDeps[0]) {
        onDeployed(createdDeps[0])
      }
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSubmitting(false)
    }
  }

  if (!open) return null

  return (
    <ModalShell overlayProps={form.formProps}>
      <form
        onSubmit={handleSubmit}
        className="flex max-h-[90vh] w-full max-w-3xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl"
      >
        <div className="flex shrink-0 items-center justify-between border-b border-hairline-soft bg-surface px-5 py-4">
          <div className="flex items-center gap-2.5">
            <div className="ui-icon-btn h-8 w-8">
              <Zap className="h-4 w-4 text-white" />
            </div>
            <div>
              <div className="font-semibold text-ink">一键快速部署新服务</div>
              <div className="text-[12px] text-muted">
                支持单文件二进制、dist 静态目录、源码构建与 Docker，一键部署到<strong>本机</strong>（免 SSH）或多台远程服务器
              </div>
            </div>
          </div>
          <button type="button" onClick={onClose} className="rounded-lg p-1 text-muted hover:bg-surface-strong hover:text-ink" aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5 text-xs">
          {/* Step 1: Pick folder & auto-detect (or Docker Image mode) */}
          <div className="rounded-lg border border-hairline-soft bg-surface p-4 space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="font-semibold text-ink">① 选择本机文件或目录（支持二进制文件、dist 目录、无需 Git）</span>
              <div className="flex items-center gap-2">
                {detecting && (
                  <span className="flex items-center gap-1 text-tone-info">
                    <Loader2 className="h-3.5 w-3.5 animate-spin" /> 识别中...
                  </span>
                )}
                <button
                  type="button"
                  onClick={() => {
                    setServiceType('docker')
                    setDockerConfig((prev) => ({ ...defaultDockerConfig(), ...prev, deploy_mode: 'image' }))
                  }}
                  className={`inline-flex items-center gap-1 rounded-md border px-2 py-1 text-[12px] font-medium transition ${
                    isDockerImageMode
                      ? 'border-hairline-strong bg-tone-info-soft text-tone-info'
                      : 'border-hairline bg-canvas text-muted hover:text-tone-info'
                  }`}
                >
                  <Container className="h-3 w-3" /> 直接部署 Docker 镜像（免本地目录）
                </button>
              </div>
            </div>

            {!isDockerImageMode && (
              <div className="flex gap-2">
                <input
                  required={!isDockerImageMode}
                  value={localDir}
                  onChange={(e) => setLocalDir(e.target.value)}
                  onBlur={() => {
                    const p = localDir.trim()
                    if (p && p !== lastDetectedPath) void detectFolder(p)
                  }}
                  placeholder="点右侧选二进制文件或 dist 目录（如 /path/to/server 或 /path/to/app/dist）"
                  className="ui-input flex-1 font-mono"
                />
                <button
                  type="button"
                  onClick={() => setPickerOpen(true)}
                  className="ui-btn ui-btn-lg shrink-0 whitespace-nowrap"
                >
                  <FolderOpen className="h-4 w-4" /> 选择文件夹 / 文件
                </button>
              </div>
            )}

            {detected && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline bg-tone-ok-soft px-3 py-2 text-tone-ok">
                <div className="flex items-start gap-2">
                  <Sparkles className="mt-0.5 h-3.5 w-3.5 shrink-0 text-tone-ok" />
                  <div>
                    <span className="font-semibold">已识别：{detected.framework}</span>
                    <span className="ml-2 text-tone-ok">{detected.notes}</span>
                  </div>
                </div>
                {serviceType !== 'docker' && (detected.has_dockerfile || detected.has_compose_file) && (
                  <button
                    type="button"
                    onClick={switchToDetectedDocker}
                    className="inline-flex shrink-0 items-center gap-1 rounded-md border border-hairline bg-tone-info-soft px-2.5 py-1 text-[12px] font-medium text-tone-info hover:bg-primary-hover/30"
                  >
                    <Container className="h-3 w-3" />
                    检测到 {detected.has_compose_file || 'Dockerfile'}，切换 Docker 部署
                  </button>
                )}
              </div>
            )}
          </div>

          {/* Step 2: Select Target Hosts + Multi-Instance */}
          <div className="rounded-lg border border-hairline-soft bg-surface p-4 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 font-semibold text-ink">
                <Server className="h-3.5 w-3.5 text-tone-info" />
                <span>② 选择部署目标（支持本机免 SSH 直连，或勾选多台服务器）</span>
              </div>
              <div className="flex items-center gap-2 text-[12px] text-body">
                <span>每个目标实例数:</span>
                <input
                  type="number"
                  min={1}
                  max={10}
                  value={replicasPerHost}
                  onChange={(e) => setReplicasPerHost(Math.max(1, Math.min(10, Number(e.target.value) || 1)))}
                  className="h-7 w-14 rounded-md border border-hairline bg-canvas px-2 text-center font-mono text-ink"
                />
                {totalInstances > 1 && (
                  <span className="rounded-full bg-tone-info-soft px-2 py-0.5 font-medium text-tone-info">
                    共部署 {totalInstances} 个实例
                  </span>
                )}
              </div>
            </div>
            {hosts.length === 0 && !canDeployLocal ? (
              <div className="text-tone-error">
                尚未添加任何机器{localCap.reason ? `（且本机执行已限制：${localCap.reason}）` : ''}，请先在「项目 · 机器」中添加目标服务器
              </div>
            ) : (
              <div className="flex flex-wrap gap-2">
                {canDeployLocal && (
                  <button
                    type="button"
                    onClick={() => toggleHost(LOCAL_HOST_ID)}
                    className={`flex items-center gap-2 rounded-lg border px-3 py-2 transition ${
                      selectedHostIds.includes(LOCAL_HOST_ID)
                        ? 'border-hairline-strong bg-tone-info-soft text-tone-info'
                        : 'border-hairline bg-canvas text-muted hover:text-ink'
                    }`}
                  >
                    <span className="h-2 w-2 rounded-full bg-tone-ok" />
                    <HardDrive className="h-3.5 w-3.5" />
                    <span className="font-medium">{localHostLabel}</span>
                    <span className="font-mono text-[12px] opacity-70">127.0.0.1 · 免 SSH</span>
                  </button>
                )}
                {hosts.map((h) => {
                  const active = selectedHostIds.includes(h.id)
                  return (
                    <button
                      type="button"
                      key={h.id}
                      onClick={() => toggleHost(h.id)}
                      className={`flex items-center gap-2 rounded-lg border px-3 py-2 transition ${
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
                      <span className="font-mono text-[12px] opacity-70">
                        {h.host} · {h.arch || 'amd64'}
                      </span>
                      {h.jump_host_name && (
                        <span className="rounded bg-tone-info-soft px-1 py-0.5 text-[11px] text-tone-info">
                          跳板
                        </span>
                      )}
                    </button>
                  )
                })}
              </div>
            )}
          </div>

          {/* Step 3: Essential Settings */}
          <div className="rounded-lg border border-hairline-soft bg-surface p-4 space-y-3">
            <div className="font-semibold text-ink">③ 确认部署与运行参数（均已自动填好，可按需微调）</div>

            <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-3">
              <div>
                <label className="ui-label">服务名称 *</label>
                <input
                  required
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="my-service"
                  className="ui-input"
                />
              </div>
              <div>
                <label className="ui-label">部署类型</label>
                <select
                  value={serviceType}
                  onChange={(e) => {
                    const nextType = e.target.value as 'binary' | 'frontend' | 'script' | 'docker'
                    setServiceType(nextType)
                    if (nextType === 'frontend') setEnableCaddy(true)
                  }}
                  className="ui-select"
                >
                  <option value="binary">预编译 / Go / Rust 二进制</option>
                  <option value="frontend">前端 / 静态文件站点</option>
                  <option value="script">Node.js dist / Python / 通用目录</option>
                  <option value="docker">Docker 容器 / Compose</option>
                </select>
              </div>
              <div>
                <label className="ui-label">{onlyLocalSelected ? '本地部署目录（支持 ~/）' : '目标安装目录'}</label>
                <input
                  value={remoteDir}
                  onChange={(e) => setRemoteDir(e.target.value)}
                  placeholder={onlyLocalSelected ? '~/.dashbord/apps/...' : '/opt/dashbord/apps/...'}
                  className="ui-input font-mono"
                />
              </div>
            </div>

            {onlyLocalSelected && serviceType !== 'frontend' && serviceType !== 'docker' && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-hairline bg-canvas px-3 py-2 text-[12px]">
                <span className="font-medium text-ink">本机进程托管方式</span>
                <div className="inline-flex rounded-lg border border-hairline bg-surface p-0.5">
                  <button
                    type="button"
                    onClick={() => setLocalProcessMode('process')}
                    className={`rounded-md px-2.5 py-1 font-medium ${
                      localProcessMode === 'process' ? 'bg-primary text-white' : 'text-muted hover:text-ink'
                    }`}
                  >
                    面板托管进程（免 sudo · 加入本机服务）
                  </button>
                  <button
                    type="button"
                    onClick={() => setLocalProcessMode('systemd')}
                    className={`rounded-md px-2.5 py-1 font-medium ${
                      localProcessMode === 'systemd' ? 'bg-primary text-white' : 'text-muted hover:text-ink'
                    }`}
                  >
                    系统级服务（systemd / launchd）
                  </button>
                </div>
              </div>
            )}

            {serviceType === 'docker' ? (
              <DockerConfigFields value={dockerConfig} onChange={setDockerConfig} compact />
            ) : (
              <>
                <div className="space-y-1.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <label className="text-[12px] font-medium text-muted">本地构建命令</label>
                    <label className="flex cursor-pointer items-center gap-1.5 text-[12px] text-body">
                      <input
                        type="checkbox"
                        checked={skipBuild}
                        onChange={(e) => setSkipBuild(e.target.checked)}
                        className=""
                      />
                      跳过构建（直接同步目录文件，无需手动压缩）
                    </label>
                  </div>
                  {!skipBuild && (
                    <input
                      value={buildCommand}
                      onChange={(e) => setBuildCommand(e.target.value)}
                      placeholder="留空则不构建，直接同步文件"
                      className="ui-input font-mono"
                    />
                  )}
                </div>

                {serviceType !== 'frontend' && (
                  <div className="grid grid-cols-12 items-end gap-3">
                    <div className="col-span-8">
                      <label className="ui-label">
                        {onlyLocalSelected && localProcessMode === 'process'
                          ? '本机启动命令（随面板自动守护 & 异常自愈）'
                          : '启动命令（自动注册 systemd / launchd 开机自启）'}
                      </label>
                      <input
                        required
                        value={execStart}
                        onChange={(e) => setExecStart(e.target.value)}
                        placeholder="./server --addr 127.0.0.1:8080"
                        className="ui-input font-mono"
                      />
                    </div>
                    <div className="col-span-4">
                      <div className="mb-1.5 flex items-center justify-between text-[12px] font-medium leading-4 text-muted">
                        <span>监听端口</span>
                        <label className="flex cursor-pointer items-center gap-1 text-[11px] font-normal text-body">
                          <input
                            type="checkbox"
                            checked={enableHealth}
                            onChange={(e) => setEnableHealth(e.target.checked)}
                            className=""
                          />
                          端口探测
                        </label>
                      </div>
                      <input
                        value={backendPort}
                        onChange={(e) => setBackendPort(e.target.value)}
                        placeholder="8080"
                        className="ui-input font-mono"
                      />
                    </div>
                  </div>
                )}

                {serviceType === 'script' && (
                  <div>
                    <label className="ui-label">解压后钩子命令（可选，编译好的 dist 若无需装依赖请留空）</label>
                    <input
                      value={postExtractCmd}
                      onChange={(e) => setPostExtractCmd(e.target.value)}
                      placeholder="留空则直接启动；如 npm ci --omit=dev 或 uv sync"
                      className="ui-input font-mono"
                    />
                  </div>
                )}

                <div className="rounded-lg border border-hairline-soft bg-canvas p-2.5 space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="text-[12px] text-body">
                      <span className="font-medium text-ink">上传文件映射：</span>
                      <span className="font-mono text-muted">
                        {(mappings.length > 0 ? mappings : [{ source: '.', target: '.', executable: false }])
                          .map((m) => `${m.source || '.'} → ${m.target || '.'}${m.executable ? ' (+x)' : ''}`)
                          .join('，')}
                      </span>
                    </div>
                    <button
                      type="button"
                      onClick={() => setShowMappings((v) => !v)}
                      className="text-[12px] text-tone-info hover:underline"
                    >
                      {showMappings ? '收起映射' : '自定义上传文件/子目录'}
                    </button>
                  </div>
                  {showMappings && (
                    <div className="space-y-2 pt-1">
                      <div className="text-[11.5px] text-muted">
                        默认上传所选路径全部内容（单文件为 <code className="font-mono">. → 文件名</code>）；也可改为只上传子目录如 <code className="font-mono">dist → .</code> 或添加多个跨目录文件。
                      </div>
                      {mappings.map((m, idx) => (
                        <div key={idx} className="flex flex-wrap items-center gap-1.5">
                          <div className="flex min-w-[160px] flex-1 gap-1">
                            <input
                              value={m.source}
                              onChange={(e) => {
                                const next = [...mappings]
                                next[idx] = { ...m, source: e.target.value }
                                setMappings(next)
                              }}
                              placeholder="源路径（如 . 或 dist 或 /abs/path）"
                              className="ui-input flex-1 font-mono"
                            />
                            <button
                              type="button"
                              onClick={() => setMappingPickerIdx(idx)}
                              className="ui-icon-btn h-9 w-9"
                              title="浏览选择文件或目录"
                            >
                              <FolderOpen className="h-3.5 w-3.5" />
                            </button>
                          </div>
                          <span className="text-muted">→</span>
                          <input
                            value={m.target}
                            onChange={(e) => {
                              const next = [...mappings]
                              next[idx] = { ...m, target: e.target.value }
                              setMappings(next)
                            }}
                            placeholder="远端路径（如 . 或 server）"
                            className="ui-input w-36 font-mono"
                          />
                          <label className="flex items-center gap-1 text-[12px] text-muted">
                            <input
                              type="checkbox"
                              checked={m.executable}
                              onChange={(e) => {
                                const next = [...mappings]
                                next[idx] = { ...m, executable: e.target.checked }
                                setMappings(next)
                              }}
                            />
                            +x
                          </label>
                          <button
                            type="button"
                            onClick={() => setMappings(mappings.filter((_, i) => i !== idx))}
                            className="p-1 text-muted hover:text-tone-error"
                            aria-label="删除映射"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      ))}
                      <button
                        type="button"
                        onClick={() => setMappings([...mappings, { source: '', target: '.', executable: false }])}
                        className="ui-btn h-7 px-2 text-[12px]"
                      >
                        <Plus className="h-3 w-3" /> 添加上传项
                      </button>
                    </div>
                  )}
                </div>
              </>
            )}

            {!isDockerImageMode && (
              <IgnorePatternsEditor
                value={ignorePatterns}
                onChange={setIgnorePatterns}
                localDir={localDir}
                compact
                onPickerOpenChange={setIgnorePickerOpen}
                onNotify={onNotify}
              />
            )}

            {!isDockerImageMode && (
              <SharedPathsEditor
                value={sharedPaths}
                onChange={setSharedPaths}
                localDir={localDir}
                compact
                onPickerOpenChange={setSharedPickerOpen}
                onNotify={onNotify}
              />
            )}

            {/* Service Environment Variables */}
            <EnvVarsEditor
              title="服务环境变量（可选，自动写入 shared/.env 供所有实例继承）"
              value={envVars}
              onChange={setEnvVars}
            />

            {/* Optional Caddy Reverse Proxy / Static Hosting right inside the wizard */}
            <div className="rounded-lg border border-hairline bg-tone-info-soft p-3 space-y-2.5">
              <label className="flex cursor-pointer items-center gap-2 font-medium text-tone-info">
                <input
                  type="checkbox"
                  checked={enableCaddy}
                  onChange={(e) => setEnableCaddy(e.target.checked)}
                  className=""
                />
                <Globe className="h-3.5 w-3.5" />
                {serviceType === 'frontend'
                  ? '同时配置 Caddy 托管静态站点（取消勾选则仅同步静态文件至目录，适合自有 Nginx 等）'
                  : '同时配置 Caddy 反向代理（前提：目标机已装 Caddy）'}
              </label>
              {!enableCaddy && serviceType === 'frontend' && (
                <div className="pl-5 text-[12px] text-muted">
                  当前仅同步静态产物并原子切换 <code className="font-mono">current</code> 软链目录，不写入或重载 Caddy 配置。
                </div>
              )}
              {enableCaddy && (
                <div className="space-y-2.5 pl-5">
                  <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                    <select
                      value={caddyMode}
                      onChange={(e) => setCaddyMode(e.target.value as any)}
                      className="ui-select"
                    >
                      <option value="domain">公网域名自动 HTTPS (443)</option>
                      <option value="domain_custom_https">域名自定义 HTTPS 端口 (如 :8443)</option>
                      <option value="domain_http">域名仅 HTTP (80，避开 443)</option>
                      <option value="port">内网/无域名 (http://:端口)</option>
                      <option value="internal_tls">内网自签 HTTPS</option>
                    </select>
                    <input
                      value={caddyAddr}
                      onChange={(e) => setCaddyAddr(e.target.value)}
                      placeholder={
                        caddyMode === 'domain' || caddyMode === 'domain_http'
                          ? cfConfig?.default_zone_name
                            ? `app.${cfConfig.default_zone_name}`
                            : 'web.example.com'
                          : caddyMode === 'domain_custom_https'
                          ? 'web.example.com:8443'
                          : ':8080'
                      }
                      className="ui-input font-mono"
                    />
                  </div>
                  {(caddyMode === 'domain' || caddyMode === 'domain_http' || caddyMode === 'domain_custom_https') &&
                    !onlyLocalSelected &&
                    cfConfig?.configured && (
                      <div className="flex flex-wrap items-center gap-4 rounded-lg border border-hairline bg-tone-warn-soft px-3 py-2 text-[12px] text-tone-warn">
                        <label className="flex cursor-pointer items-center gap-1.5 font-medium">
                          <input
                            type="checkbox"
                            checked={syncCFDNS}
                            onChange={(e) => setSyncCFDNS(e.target.checked)}
                            className=""
                          />
                          <Cloud className="h-3.5 w-3.5 text-tone-warn" />
                          使用当前托管的 Cloudflare DNS 解析此域名（其他平台管理域名请勿勾选）
                        </label>
                        {syncCFDNS && (
                          <label className="flex cursor-pointer items-center gap-1.5 text-tone-warn">
                            <input
                              type="checkbox"
                              checked={cfProxied}
                              onChange={(e) => setCFProxied(e.target.checked)}
                              className=""
                            />
                            开启小黄云代理 (Proxied)
                          </label>
                        )}
                      </div>
                    )}
                  {serviceType === 'frontend' && (
                    <div className="space-y-2.5 rounded-lg border border-hairline bg-canvas p-3 text-body">
                      <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                        <div>
                          <label className="ui-label">URL 访问路径前缀</label>
                          <input
                            value={staticPrefix}
                            onChange={(e) => setStaticPrefix(e.target.value)}
                            placeholder="/ 或 /admin"
                            className="ui-input font-mono"
                          />
                        </div>
                        <div>
                          <label className="ui-label">产物内子目录（可选）</label>
                          <input
                            value={staticSub}
                            onChange={(e) => setStaticSub(e.target.value)}
                            placeholder="留空即 current，如 dist"
                            className="ui-input font-mono"
                          />
                        </div>
                        <div>
                          <label className="ui-label">自定义静态根目录（可选）</label>
                          <input
                            value={staticRoot}
                            onChange={(e) => setStaticRoot(e.target.value)}
                            placeholder={`${remoteDir.trim() || (onlyLocalSelected ? '~/.dashbord/apps/app' : '/opt/dashbord/apps/app')}/current`}
                            className="ui-input font-mono"
                          />
                        </div>
                      </div>
                      <div className="flex flex-wrap items-center gap-4 text-[12px]">
                        <label className="flex cursor-pointer items-center gap-1.5 text-ink">
                          <input
                            type="checkbox"
                            checked={spaFallback}
                            onChange={(e) => setSpaFallback(e.target.checked)}
                          />
                          SPA 单页路由兜底 (try_files /index.html)
                        </label>
                        <label className="flex cursor-pointer items-center gap-1.5 text-ink">
                          <input
                            type="checkbox"
                            checked={browseFiles}
                            onChange={(e) => setBrowseFiles(e.target.checked)}
                          />
                          允许目录文件列表 (browse)
                        </label>
                      </div>
                      <div className="grid grid-cols-1 items-center gap-2 border-t border-hairline-soft pt-2 sm:grid-cols-12">
                        <span className="text-[12px] text-muted sm:col-span-3">同域 API 反代（可选）：</span>
                        <input
                          value={frontendApiPath}
                          onChange={(e) => setFrontendApiPath(e.target.value)}
                          placeholder="/api/*"
                          className="ui-input font-mono sm:col-span-3"
                        />
                        <input
                          value={frontendApiTarget}
                          onChange={(e) => setFrontendApiTarget(e.target.value)}
                          placeholder="留空不反代，如 127.0.0.1:8080"
                          className="ui-input font-mono sm:col-span-4"
                        />
                        <label className="flex cursor-pointer items-center gap-1 text-[12px] text-muted sm:col-span-2">
                          <input
                            type="checkbox"
                            checked={frontendApiStrip}
                            onChange={(e) => setFrontendApiStrip(e.target.checked)}
                          />
                          剥离前缀
                        </label>
                      </div>
                    </div>
                  )}
                </div>
              )}
            </div>
          </div>
        </div>

        <div className="flex shrink-0 items-center justify-between border-t border-hairline-soft bg-surface px-5 py-3.5">
          <span className="text-[12px] text-muted">
            {totalInstances > 1
              ? `提交后将创建 ${totalInstances} 个部署实例，并自动进入批量发布控制台`
              : '提交后会自动保存模板与部署配置，并立刻启动实时部署'}
          </span>
          <div className="flex items-center gap-2">
            <button type="button" onClick={onClose} className="inline-flex h-9 items-center rounded-lg px-3.5 text-xs text-muted hover:bg-surface-strong">
              取消
            </button>
            <button
              type="submit"
              disabled={submitting || (!isDockerImageMode && !localDir) || selectedHostIds.length === 0}
              className="ui-btn ui-btn-primary"
            >
              {submitting ? <Loader2 className="h-4 w-4 animate-spin" /> : <Rocket className="h-4 w-4" />}
              {totalInstances > 1 ? `保存并批量部署 (${totalInstances} 实例)` : '保存并立即部署'}
            </button>
          </div>
        </div>
      </form>

      <FolderPickerModal
        open={pickerOpen}
        allowFile
        title="选择本机项目文件夹或单文件（二进制 / dist）"
        onClose={() => setPickerOpen(false)}
        onSelect={detectFolder}
      />
      <FolderPickerModal
        open={mappingPickerIdx !== null}
        initialPath={localDir}
        allowFile
        title="选择要上传的本地文件或文件夹"
        onClose={() => setMappingPickerIdx(null)}
        onSelect={(chosen) => {
          if (mappingPickerIdx === null) return
          setMappings((prev) => {
            const next = [...prev]
            next[mappingPickerIdx] = { ...next[mappingPickerIdx], source: chosen }
            return next
          })
          setMappingPickerIdx(null)
        }}
      />
    </ModalShell>
  )
}
