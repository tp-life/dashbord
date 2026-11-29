import { useEffect, useState } from 'react'
import { Cloud, Container, FolderOpen, Globe, Loader2, Rocket, Server, Sparkles, X, Zap } from 'lucide-react'
import { api } from '../../../api'
import { useEscape } from '../../../hooks/useEscape'
import { defaultDockerConfig, DockerConfigFields } from './DockerConfigFields'
import { EnvVarsEditor } from '../../../components/EnvVarsEditor'
import { FolderPickerModal } from './FolderPickerModal'
import type { ArtifactMapping, CloudflareConfig, CloudflareUpsertResult, Deployment, DockerConfig, EnvVar, Host, Project } from '../../../types'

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
  const [localDir, setLocalDir] = useState('')
  const [pickerOpen, setPickerOpen] = useState(false)
  const [detecting, setDetecting] = useState(false)
  const [detected, setDetected] = useState<DetectedProject | null>(null)

  const [name, setName] = useState('')
  const [serviceType, setServiceType] = useState<'binary' | 'frontend' | 'script' | 'docker'>('binary')
  const [buildCommand, setBuildCommand] = useState('')
  const [skipBuild, setSkipBuild] = useState(false)
  const [mappings, setMappings] = useState<ArtifactMapping[]>([])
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
  const [syncCFDNS, setSyncCFDNS] = useState(false)
  const [cfProxied, setCFProxied] = useState(false)
  const [backendPort, setBackendPort] = useState('8080')
  const [enableHealth, setEnableHealth] = useState(true)
  const [envVars, setEnvVars] = useState<EnvVar[]>([])
  const [submitting, setSubmitting] = useState(false)

  useEscape(open && !pickerOpen && !submitting, onClose)

  useEffect(() => {
    if (!open) return
    setLocalDir('')
    setDetected(null)
    setName('')
    setServiceType('binary')
    setBuildCommand('')
    setSkipBuild(false)
    setMappings([])
    setExecStart('')
    setPostExtractCmd('')
    setRemoteDir('')
    setDockerConfig(defaultDockerConfig())
    setEnableCaddy(false)
    setCaddyAddr('')
    setSyncCFDNS(Boolean(cfConfig?.configured))
    setCFProxied(Boolean(cfConfig?.default_proxied))
    setBackendPort('8080')
    setEnvVars([])
    setReplicasPerHost(1)
    setSelectedHostIds(hosts.length > 0 ? [hosts[0].id] : [])
  }, [open, hosts, cfConfig?.configured, cfConfig?.default_proxied])

  const detectFolder = async (dirPath: string) => {
    setLocalDir(dirPath)
    setDetecting(true)
    try {
      const res = await api<DetectedProject>('/api/fs/detect-project', {
        method: 'POST',
        body: JSON.stringify({ path: dirPath }),
      })
      setDetected(res)
      setName(res.name)
      setServiceType(res.service_type)
      setBuildCommand(res.build_command || '')
      setSkipBuild(!res.build_command)
      setMappings(res.artifact_mappings || [{ source: '.', target: '.', executable: false }])
      setExecStart(res.default_exec_start || '')
      setPostExtractCmd(res.post_extract_cmd || '')
      setRemoteDir(res.default_remote_dir || `/opt/dashbord/apps/${res.slug}`)
      setDockerConfig({ ...defaultDockerConfig(), ...(res.default_docker_config || {}) })
      setBackendPort(res.suggest_port || '8080')
      setEnableCaddy(res.service_type === 'frontend')
      setEnableHealth(res.service_type !== 'frontend')
    } catch (e: any) {
      onNotify('自动识别目录失败: ' + e.message, true)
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
    setSelectedHostIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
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
      onNotify('请至少选择一台目标机器', true)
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
          ignore_patterns: ['.git', 'node_modules', '.venv', '__pycache__', '.DS_Store'],
          default_remote_dir: remoteDir.trim() || `/opt/dashbord/apps/${slugBase}`,
          default_exec_start: serviceType === 'docker' ? '' : execStart.trim(),
          post_extract_cmd: postExtractCmd.trim(),
          keep_releases: 5,
          default_env_vars: cleanedEnv,
          default_docker_config: serviceType === 'docker' ? dockerConfig : defaultDockerConfig(),
        }),
      })

      // 1.5 Optional Cloudflare DNS auto-upsert BEFORE deploying Caddy
      const isDomainCaddy = caddyMode === 'domain' || caddyMode === 'domain_http' || caddyMode === 'domain_custom_https'
      const cleanDomain = caddyAddr
        .trim()
        .replace(/^https?:\/\//, '')
        .replace(/\/.*$/, '')
        .replace(/:\d+$/, '')
      if (enableCaddy && isDomainCaddy && syncCFDNS && cfConfig?.configured && cleanDomain && selectedHostIds.length > 0) {
        const dnsRes = await api<CloudflareUpsertResult>('/api/cloudflare/records/upsert', {
          method: 'POST',
          body: JSON.stringify({
            domain: cleanDomain,
            host_id: selectedHostIds[0],
            use_jump_ip: true,
            proxied: cfProxied,
            comment: `Dashbord QuickDeploy (${proj.name})`,
          }),
        })
        onNotify(
          `Cloudflare DNS ${dnsRes.action === 'created' ? '已新建' : '已更新'}: ${dnsRes.record.name} → ${dnsRes.record.content}`,
        )
      }

      // 2. Bind Deployment(s) for each selected host (and replicasPerHost)
      const isFrontend = serviceType === 'frontend'
      const isDocker = serviceType === 'docker'
      const processMode: Deployment['process_mode'] = isFrontend ? 'static' : isDocker ? 'docker' : 'systemd'

      const templateDep: Partial<Deployment> = {
        remote_dir: remoteDir.trim() || proj.default_remote_dir,
        process_mode: processMode,
        service_name: `dashbord-${proj.slug}`,
        exec_start: isFrontend || isDocker ? '' : execStart.trim(),
        auto_start: true,
        env_vars: [],
        config_files: [],
        docker_config: isDocker ? dockerConfig : defaultDockerConfig(),
        health_check_type: !isFrontend && enableHealth && backendPort ? 'tcp' : 'none',
        health_check_target: !isFrontend && enableHealth && backendPort ? `127.0.0.1:${backendPort}` : '',
        health_check_timeout: 15,
        caddy_enabled: enableCaddy,
        caddy_config: {
          mode: caddyMode,
          listen_addr: caddyAddr.trim() || (caddyMode === 'port' ? ':8080' : ''),
          serve_static: isFrontend,
          static_sub: '',
          spa_fallback: isFrontend,
          upstreams: !isFrontend && backendPort ? [{ path: '/', target: `127.0.0.1:${backendPort}`, strip_prefix: false }] : [],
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
        const h = hosts.find((x) => x.id === selectedHostIds[0])
        const dep = await api<Deployment>('/api/deployments', {
          method: 'POST',
          body: JSON.stringify({
            ...templateDep,
            project_id: proj.id,
            host_id: selectedHostIds[0],
            run_user: h?.username || 'ubuntu',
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
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-sm">
      <form
        onSubmit={handleSubmit}
        className="flex max-h-[90vh] w-full max-w-3xl flex-col overflow-hidden rounded-2xl border border-indigo-500/40 bg-slate-900 shadow-2xl"
      >
        <div className="flex shrink-0 items-center justify-between border-b border-slate-800 bg-gradient-to-r from-indigo-950/60 to-slate-900 px-5 py-4">
          <div className="flex items-center gap-2.5">
            <div className="flex h-8 w-8 items-center justify-center rounded-lg bg-indigo-600">
              <Zap className="h-4 w-4 text-white" />
            </div>
            <div>
              <div className="font-semibold text-slate-100">一键快速部署新服务</div>
              <div className="text-[11px] text-slate-400">
                支持原生二进制 / 前端 / Python / Docker 容器与多机多实例一键批量部署
              </div>
            </div>
          </div>
          <button type="button" onClick={onClose} className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-white">
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5 text-xs">
          {/* Step 1: Pick folder & auto-detect (or Docker Image mode) */}
          <div className="rounded-xl border border-slate-800 bg-slate-950/60 p-4 space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="font-semibold text-slate-200">① 选择本机项目目录（自动识别 Go / 前端 / Python / Docker）</span>
              <div className="flex items-center gap-2">
                {detecting && (
                  <span className="flex items-center gap-1 text-indigo-300">
                    <Loader2 className="h-3.5 w-3.5 animate-spin" /> 识别中...
                  </span>
                )}
                <button
                  type="button"
                  onClick={() => {
                    setServiceType('docker')
                    setDockerConfig((prev) => ({ ...defaultDockerConfig(), ...prev, deploy_mode: 'image' }))
                  }}
                  className={`inline-flex items-center gap-1 rounded-md border px-2 py-1 text-[11px] font-medium transition ${
                    isDockerImageMode
                      ? 'border-sky-500 bg-sky-500/20 text-sky-200'
                      : 'border-slate-700 bg-slate-900 text-slate-400 hover:text-sky-300'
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
                  onBlur={() => localDir.trim() && !detected && detectFolder(localDir.trim())}
                  placeholder="点右侧选文件夹（或直接粘贴路径如 /Users/tp/work/person/my-app）"
                  className="ui-input flex-1 font-mono"
                />
                <button
                  type="button"
                  onClick={() => setPickerOpen(true)}
                  className="inline-flex h-9 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border border-indigo-500/40 bg-indigo-600/20 px-3.5 font-medium text-indigo-200 hover:bg-indigo-600/30"
                >
                  <FolderOpen className="h-4 w-4" /> 选择文件夹 / 文件
                </button>
              </div>
            )}

            {detected && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-emerald-200">
                <div className="flex items-start gap-2">
                  <Sparkles className="mt-0.5 h-3.5 w-3.5 shrink-0 text-emerald-400" />
                  <div>
                    <span className="font-semibold">已识别：{detected.framework}</span>
                    <span className="ml-2 text-emerald-300/80">{detected.notes}</span>
                  </div>
                </div>
                {serviceType !== 'docker' && (detected.has_dockerfile || detected.has_compose_file) && (
                  <button
                    type="button"
                    onClick={switchToDetectedDocker}
                    className="inline-flex shrink-0 items-center gap-1 rounded-md border border-sky-500/40 bg-sky-500/20 px-2.5 py-1 text-[11px] font-medium text-sky-200 hover:bg-sky-500/30"
                  >
                    <Container className="h-3 w-3" />
                    检测到 {detected.has_compose_file || 'Dockerfile'}，切换 Docker 部署
                  </button>
                )}
              </div>
            )}
          </div>

          {/* Step 2: Select Target Hosts + Multi-Instance */}
          <div className="rounded-xl border border-slate-800 bg-slate-950/60 p-4 space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 font-semibold text-slate-200">
                <Server className="h-3.5 w-3.5 text-indigo-400" />
                <span>② 选择部署目标机器（可多选，支持多实例）</span>
              </div>
              <div className="flex items-center gap-2 text-[11px] text-slate-300">
                <span>每台机器实例数:</span>
                <input
                  type="number"
                  min={1}
                  max={10}
                  value={replicasPerHost}
                  onChange={(e) => setReplicasPerHost(Math.max(1, Math.min(10, Number(e.target.value) || 1)))}
                  className="h-7 w-14 rounded-md border border-slate-700 bg-slate-900 px-2 text-center font-mono text-slate-100"
                />
                {totalInstances > 1 && (
                  <span className="rounded-full bg-indigo-500/20 px-2 py-0.5 font-medium text-indigo-300">
                    共部署 {totalInstances} 台实例
                  </span>
                )}
              </div>
            </div>
            {hosts.length === 0 ? (
              <div className="text-rose-300">尚未添加任何机器，请先前往「机器管理」添加目标服务器</div>
            ) : (
              <div className="flex flex-wrap gap-2">
                {hosts.map((h) => {
                  const active = selectedHostIds.includes(h.id)
                  return (
                    <button
                      type="button"
                      key={h.id}
                      onClick={() => toggleHost(h.id)}
                      className={`flex items-center gap-2 rounded-lg border px-3 py-2 transition ${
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
                      <span className="font-mono text-[11px] opacity-70">
                        {h.host} · {h.arch || 'amd64'}
                      </span>
                      {h.jump_host_name && (
                        <span className="rounded bg-violet-500/20 px-1 py-0.5 text-[10px] text-violet-300">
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
          <div className="rounded-xl border border-slate-800 bg-slate-950/60 p-4 space-y-3">
            <div className="font-semibold text-slate-200">③ 确认部署与运行参数（均已自动填好，可按需微调）</div>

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
                  onChange={(e) => setServiceType(e.target.value as any)}
                  className="ui-select"
                >
                  <option value="binary">编译二进制 (Go/Rust)</option>
                  <option value="frontend">前端静态站点</option>
                  <option value="script">Python / Node / 通用目录</option>
                  <option value="docker">Docker 容器 / Compose</option>
                </select>
              </div>
              <div>
                <label className="ui-label">远端安装目录</label>
                <input
                  value={remoteDir}
                  onChange={(e) => setRemoteDir(e.target.value)}
                  placeholder="/opt/dashbord/apps/..."
                  className="ui-input font-mono"
                />
              </div>
            </div>

            {serviceType === 'docker' ? (
              <DockerConfigFields value={dockerConfig} onChange={setDockerConfig} compact />
            ) : (
              <>
                <div className="space-y-1.5">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <label className="text-[11px] font-medium text-slate-400">本地构建命令</label>
                    <label className="flex cursor-pointer items-center gap-1.5 text-[11px] text-slate-300">
                      <input
                        type="checkbox"
                        checked={skipBuild}
                        onChange={(e) => setSkipBuild(e.target.checked)}
                        className="accent-indigo-500"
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
                      <label className="ui-label">远端启动命令（自动注册 systemd 开机自启）</label>
                      <input
                        required
                        value={execStart}
                        onChange={(e) => setExecStart(e.target.value)}
                        placeholder="./server --addr 127.0.0.1:8080"
                        className="ui-input font-mono"
                      />
                    </div>
                    <div className="col-span-4">
                      <div className="mb-1.5 flex items-center justify-between text-[11px] font-medium leading-4 text-slate-400">
                        <span>监听端口</span>
                        <label className="flex cursor-pointer items-center gap-1 text-[10px] font-normal text-slate-300">
                          <input
                            type="checkbox"
                            checked={enableHealth}
                            onChange={(e) => setEnableHealth(e.target.checked)}
                            className="accent-emerald-500"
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
              </>
            )}

            {/* Service Environment Variables */}
            <EnvVarsEditor
              title="服务环境变量（可选，自动写入 shared/.env 供所有实例继承）"
              value={envVars}
              onChange={setEnvVars}
            />

            {/* Optional Caddy Reverse Proxy right inside the wizard */}
            <div className="rounded-lg border border-cyan-500/25 bg-cyan-500/5 p-3 space-y-2.5">
              <label className="flex cursor-pointer items-center gap-2 font-medium text-cyan-200">
                <input
                  type="checkbox"
                  checked={enableCaddy}
                  onChange={(e) => setEnableCaddy(e.target.checked)}
                  className="accent-cyan-500"
                />
                <Globe className="h-3.5 w-3.5" />
                同时配置 Caddy 反向代理 / 静态托管（前提：目标机已装 Caddy）
              </label>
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
                            : 'api.example.com'
                          : caddyMode === 'domain_custom_https'
                          ? 'api.example.com:8443'
                          : ':9080'
                      }
                      className="ui-input font-mono"
                    />
                  </div>
                  {(caddyMode === 'domain' || caddyMode === 'domain_http' || caddyMode === 'domain_custom_https') &&
                    cfConfig?.configured && (
                      <div className="flex flex-wrap items-center gap-4 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-[11px] text-amber-200">
                        <label className="flex cursor-pointer items-center gap-1.5 font-medium">
                          <input
                            type="checkbox"
                            checked={syncCFDNS}
                            onChange={(e) => setSyncCFDNS(e.target.checked)}
                            className="accent-amber-500"
                          />
                          <Cloud className="h-3.5 w-3.5 text-amber-400" />
                          自动在 Cloudflare 创建/更新此域名 DNS A 记录
                        </label>
                        {syncCFDNS && (
                          <label className="flex cursor-pointer items-center gap-1.5 text-amber-100/90">
                            <input
                              type="checkbox"
                              checked={cfProxied}
                              onChange={(e) => setCFProxied(e.target.checked)}
                              className="accent-amber-500"
                            />
                            开启小黄云代理 (Proxied)
                          </label>
                        )}
                      </div>
                    )}
                </div>
              )}
            </div>
          </div>
        </div>

        <div className="flex shrink-0 items-center justify-between border-t border-slate-800 bg-slate-950/70 px-5 py-3.5">
          <span className="text-[11px] text-slate-500">
            {totalInstances > 1
              ? `提交后将创建 ${totalInstances} 个部署实例，并自动进入批量发布控制台`
              : '提交后会自动保存模板与部署配置，并立刻启动实时部署'}
          </span>
          <div className="flex items-center gap-2">
            <button type="button" onClick={onClose} className="inline-flex h-9 items-center rounded-lg px-3.5 text-xs text-slate-400 hover:bg-slate-800">
              取消
            </button>
            <button
              type="submit"
              disabled={submitting || (!isDockerImageMode && !localDir) || selectedHostIds.length === 0}
              className="inline-flex h-9 items-center gap-2 rounded-lg bg-indigo-600 px-4 text-xs font-semibold text-white shadow hover:bg-indigo-500 disabled:opacity-40"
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
        title="选择本机项目文件夹或单文件"
        onClose={() => setPickerOpen(false)}
        onSelect={detectFolder}
      />
    </div>
  )
}
