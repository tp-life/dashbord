import { Fragment, useEffect, useMemo, useState } from 'react'
import {
  Archive,
  Box,
  ChevronDown,
  ChevronRight,
  Edit2,
  FolderOpen,
  Hammer,
  KeyRound,
  Loader2,
  Pin,
  Plus,
  Search,
  Sparkles,
  Trash2,
  Upload,
  X,
} from 'lucide-react'
import { api, formatBytes, formatTime, wsUrl } from '../../../api'
import type { ConfirmState } from '../../../components/ConfirmModal'
import { defaultDockerConfig, DockerConfigFields } from '../components/DockerConfigFields'
import { EnvVarsEditor } from '../../../components/EnvVarsEditor'
import { FolderPickerModal } from '../components/FolderPickerModal'
import { useFormGuard } from '../../../hooks/useFormGuard'
import type { Artifact, ArtifactMapping, Deployment, DockerConfig, Project } from '../../../types'
import { Card, EmptyState, PageHeader, Pill, RowMenu, SearchField, Segmented, Tag, Toolbar } from '../../../ui/kit'

interface Props {
  projects: Project[]
  deployments: Deployment[]
  onRefresh: () => void
  onOpenEnv: (p: Project) => void
  onRequestConfirm: (state: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
  /** Service to scroll to, expand and highlight (from a jump on another page); seq re-triggers. */
  focusId?: string
  focusSeq?: number
  onOpenDeployment: (d: Deployment) => void
}

const PRESETS: Record<string, Partial<Project>> = {
  binary: {
    service_type: 'binary',
    build_command: 'CGO_ENABLED=0 GOOS=${TARGET_OS} GOARCH=${TARGET_ARCH} go build -o dist/server .',
    artifact_mappings: [{ source: 'dist/server', target: 'server', executable: true }],
    default_exec_start: './server',
    post_extract_cmd: '',
  },
  frontend: {
    service_type: 'frontend',
    build_command: 'pnpm build',
    artifact_mappings: [{ source: 'dist', target: '.', executable: false }],
    default_exec_start: '',
    post_extract_cmd: '',
  },
  script: {
    service_type: 'script',
    build_command: '',
    artifact_mappings: [{ source: '.', target: '.', executable: false }],
    default_exec_start: 'uv run main.py',
    post_extract_cmd: 'uv sync --frozen || true',
  },
  docker: {
    service_type: 'docker',
    build_command: '',
    artifact_mappings: [{ source: '.', target: '.', executable: false }],
    default_exec_start: '',
    post_extract_cmd: '',
    default_docker_config: defaultDockerConfig(),
  },
  legacy: {
    service_type: 'legacy',
    build_command: '',
    artifact_mappings: [],
    default_exec_start: '',
    post_extract_cmd: '',
  },
}

const emptyProject = (): Partial<Project> => ({
  name: '',
  slug: '',
  service_type: 'binary',
  description: '',
  local_dir: '',
  build_command: PRESETS.binary.build_command,
  artifact_mappings: [{ source: 'dist/server', target: 'server', executable: true }],
  ignore_patterns: ['.git', 'node_modules', '.venv', '__pycache__', '.DS_Store'],
  default_remote_dir: '',
  default_exec_start: './server',
  post_extract_cmd: '',
  keep_releases: 5,
  default_env_vars: [],
  default_docker_config: defaultDockerConfig(),
})

export function ProjectsPage({ projects, deployments, onRefresh, onOpenEnv, onRequestConfirm, onNotify, focusId, focusSeq, onOpenDeployment }: Props) {
  const [highlight, setHighlight] = useState<string | null>(null)
  const depsByProject = useMemo(() => {
    const m = new Map<string, Deployment[]>()
    for (const d of deployments) m.set(d.project_id, [...(m.get(d.project_id) || []), d])
    return m
  }, [deployments])
  const [modalOpen, setModalOpen] = useState(false)
  const [editing, setEditing] = useState<Project | null>(null)
  const [form, setForm] = useState<Partial<Project>>(emptyProject())
  const [ignoresText, setIgnoresText] = useState('.git, node_modules, .venv, __pycache__, .DS_Store')
  const [saving, setSaving] = useState(false)
  const [search, setSearch] = useState('')
  const [typeFilter, setTypeFilter] = useState<string>('all')

  const [pickerTarget, setPickerTarget] = useState<
    { kind: 'local_dir' } | { kind: 'mapping'; index: number } | { kind: 'import_artifact'; projectId: string } | null
  >(null)

  const [expandedId, setExpandedId] = useState<string | null>(null)
  const [artifactsMap, setArtifactsMap] = useState<Record<string, Artifact[]>>({})
  const [buildingProjId, setBuildingProjId] = useState<string | null>(null)
  const [buildPlatform, setBuildPlatform] = useState('amd64')
  const [buildLogProjId, setBuildLogProjId] = useState<string | null>(null)
  const [buildLogFailed, setBuildLogFailed] = useState(false)
  const [buildLogs, setBuildLogs] = useState<string[]>([])

  const projectForm = useFormGuard(modalOpen, () => setModalOpen(false), modalOpen && pickerTarget === null && !saving)

  const filteredProjects = useMemo(() => {
    const q = search.trim().toLowerCase()
    return projects.filter((p) => {
      if (typeFilter !== 'all' && p.service_type !== typeFilter) return false
      if (!q) return true
      return (
        p.name.toLowerCase().includes(q) ||
        p.slug.toLowerCase().includes(q) ||
        p.local_dir.toLowerCase().includes(q) ||
        p.default_remote_dir.toLowerCase().includes(q)
      )
    })
  }, [projects, search, typeFilter])

  const loadArtifacts = async (projectId: string) => {
    try {
      const list = await api<Artifact[]>(`/api/projects/${projectId}/artifacts`)
      setArtifactsMap((m) => ({ ...m, [projectId]: list }))
    } catch (e: any) {
      onNotify(e.message, true)
    }
  }

  // Jumped here from 部署实例矩阵: clear filters, open the artifact library and scroll to the service.
  useEffect(() => {
    if (!focusId) return
    setSearch('')
    setTypeFilter('all')
    setExpandedId(focusId)
    loadArtifacts(focusId)
    setHighlight(focusId)
    const raf = requestAnimationFrame(() => document.getElementById(`proj-${focusId}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' }))
    const t = setTimeout(() => setHighlight(null), 2500)
    return () => {
      cancelAnimationFrame(raf)
      clearTimeout(t)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [focusId, focusSeq])

  const toggleExpand = (id: string) => {
    if (expandedId === id) {
      setExpandedId(null)
    } else {
      setExpandedId(id)
      loadArtifacts(id)
    }
  }

  const openCreate = () => {
    setEditing(null)
    const init = emptyProject()
    setForm(init)
    setIgnoresText((init.ignore_patterns || []).join(', '))
    setModalOpen(true)
  }

  const openEdit = (p: Project) => {
    setEditing(p)
    setForm({ ...p })
    setIgnoresText((p.ignore_patterns || []).join(', '))
    setModalOpen(true)
  }

  const applyPreset = (type: 'binary' | 'frontend' | 'script' | 'docker' | 'legacy') => {
    const p = PRESETS[type]
    setForm((prev) => ({
      ...prev,
      service_type: type,
      build_command: p.build_command ?? '',
      artifact_mappings: p.artifact_mappings ? [...p.artifact_mappings] : [],
      default_exec_start: p.default_exec_start ?? '',
      post_extract_cmd: p.post_extract_cmd ?? '',
      default_docker_config: p.default_docker_config ? { ...p.default_docker_config } : prev.default_docker_config || defaultDockerConfig(),
    }))
  }

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    try {
      const payload = {
        ...form,
        ignore_patterns: ignoresText
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean),
      }
      if (editing) {
        await api(`/api/projects/${editing.id}`, { method: 'PUT', body: JSON.stringify(payload) })
        onNotify('服务配置已更新')
      } else {
        await api('/api/projects', { method: 'POST', body: JSON.stringify(payload) })
        onNotify('已创建服务模板')
      }
      setModalOpen(false)
      onRefresh()
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSaving(false)
    }
  }

  const remove = (p: Project) => {
    const bound = deployments.filter((d) => d.project_id === p.id)
    onRequestConfirm({
      title: `删除服务模板 · ${p.name}`,
      description: `确定删除服务模板「${p.name} (${p.slug})」吗？`,
      impactItems: bound.map((d) => `级联移除部署绑定：${d.host_name}${d.instance_name ? ` (${d.instance_name})` : ''}`),
      confirmLabel: '确认删除服务',
      danger: true,
      onConfirm: async () => {
        try {
          await api(`/api/projects/${p.id}`, { method: 'DELETE' })
          onNotify('已删除服务')
          onRefresh()
        } catch (e: any) {
          onNotify(e.message, true)
        }
      },
    })
  }

  const buildArchiveOnly = (p: Project, arch: string, skipBuild = false) => {
    setBuildingProjId(p.id)
    setBuildLogProjId(p.id)
    setBuildLogFailed(false)
    setBuildLogs([skipBuild ? `开始直接打包 ${p.name} 本机目录入库（跳过构建）...` : `开始为 ${p.name} 执行本地构建并归档 (arch=${arch})...`])
    const ws = new WebSocket(wsUrl(`/api/projects/${p.id}/ws/build`))
    ws.onopen = () => ws.send(JSON.stringify({ arch, skip_build: skipBuild, notes: skipBuild ? '跳过构建直接打包入库' : '手动构建入库' }))
    ws.onmessage = (ev) => {
      try {
        const msg = JSON.parse(ev.data)
        if (msg.type === 'log') {
          setBuildLogs((prev) => [...prev, `[${msg.stage}] ${msg.message}`])
        } else if (msg.type === 'done') {
          setBuildLogs((prev) => [...prev, `>>> 归档完成: ${msg.artifact?.version}`])
          setBuildingProjId(null)
          loadArtifacts(p.id)
          onNotify(`${p.name} 新产物已入库`)
        } else if (msg.type === 'error') {
          setBuildLogs((prev) => [...prev, `[ERROR] ${msg.message}`])
          setBuildingProjId(null)
          setBuildLogFailed(true)
          onNotify(msg.message, true)
        }
      } catch {
        // ignore
      }
    }
    ws.onerror = () => {
      setBuildingProjId(null)
      setBuildLogFailed(true)
    }
  }

  const importLocalPath = async (projectId: string, chosenPath: string) => {
    try {
      await api(`/api/projects/${projectId}/artifacts/import-local`, {
        method: 'POST',
        body: JSON.stringify({ path: chosenPath, arch: 'any', notes: `导入本机路径: ${chosenPath}` }),
      })
      onNotify(`已直接打包入库（免手动压缩）: ${chosenPath}`)
      loadArtifacts(projectId)
    } catch (e: any) {
      onNotify(e.message, true)
    }
  }

  const autoDetectLocalDir = async (dirPath: string) => {
    if (!dirPath.trim()) return
    try {
      const res = await api<{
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
      }>('/api/fs/detect-project', {
        method: 'POST',
        body: JSON.stringify({ path: dirPath }),
      })
      setForm((prev) => ({
        ...prev,
        local_dir: dirPath,
        name: prev.name || res.name,
        slug: prev.slug || res.slug,
        service_type: res.service_type,
        build_command: res.build_command,
        artifact_mappings: res.artifact_mappings,
        default_exec_start: res.default_exec_start,
        post_extract_cmd: res.post_extract_cmd,
        default_remote_dir: prev.default_remote_dir || res.default_remote_dir,
        default_docker_config: res.default_docker_config || prev.default_docker_config || defaultDockerConfig(),
      }))
      onNotify(`已自动识别：${res.framework}`)
    } catch (e: any) {
      onNotify('自动识别失败: ' + e.message, true)
    }
  }

  const uploadArtifact = async (projectId: string, file: File) => {
    const fd = new FormData()
    fd.append('file', file)
    fd.append('arch', 'any')
    fd.append('notes', `手动上传: ${file.name}`)
    try {
      await api(`/api/projects/${projectId}/artifacts/upload`, { method: 'POST', body: fd })
      onNotify(`已上传并归档 ${file.name}`)
      loadArtifacts(projectId)
    } catch (e: any) {
      onNotify(e.message, true)
    }
  }

  const togglePin = async (a: Artifact) => {
    await api(`/api/artifacts/${a.id}`, {
      method: 'PUT',
      body: JSON.stringify({ pinned: !a.pinned, notes: a.notes }),
    })
    loadArtifacts(a.project_id)
  }

  const deleteArtifact = (a: Artifact) => {
    onRequestConfirm({
      title: `删除归档包 · ${a.version}`,
      description: `确定从本地产物仓库删除版本 ${a.version} (${formatBytes(a.size_bytes)}) 吗？`,
      confirmLabel: '删除产物',
      danger: true,
      onConfirm: async () => {
        await api(`/api/artifacts/${a.id}`, { method: 'DELETE' })
        loadArtifacts(a.project_id)
      },
    })
  }

  const mappings = form.artifact_mappings || []

  return (
    <div className="space-y-6">
      <PageHeader
        title="服务与产物库"
        description={
          <>
            每个服务绑定一个本机目录，可保存加密的默认环境变量和 Docker 配置模板；稳定版产物归档在 <code className="font-mono text-body">~/.dashbord/artifacts/</code>。
          </>
        }
        meta={projects.length > 0 && <span><span className="font-medium text-ink">{projects.length}</span> 个服务模板</span>}
        actions={
          <button onClick={openCreate} className="ui-btn ui-btn-primary ui-btn-lg">
            <Plus className="h-4 w-4" /> 新建服务模板
          </button>
        }
      />

      {projects.length > 0 && (
        <Toolbar>
          <SearchField value={search} onChange={setSearch} placeholder="搜索服务名称、Slug 或本机目录" />
          <Segmented
            value={typeFilter}
            onChange={setTypeFilter}
            options={[
              { value: 'all', label: '全部' },
              { value: 'binary', label: '二进制' },
              { value: 'docker', label: 'Docker' },
              { value: 'frontend', label: '前端静态' },
              { value: 'script', label: 'Python / Node' },
              { value: 'legacy', label: '存量纳管' },
            ]}
          />
        </Toolbar>
      )}

      {projects.length === 0 ? (
        <EmptyState
          icon={Box}
          title="还没有服务模板"
          description="每个服务绑定一个本机项目目录，保存构建命令、产物映射与默认环境变量，之后即可一键发版到任意机器。"
          action={
            <button type="button" onClick={openCreate} className="ui-btn ui-btn-primary">
              <Plus className="h-4 w-4" /> 新建服务模板
            </button>
          }
        />
      ) : filteredProjects.length === 0 ? (
        <EmptyState icon={Search} title="没有匹配的服务模板" description="换个关键词或类型试试。" />
      ) : (
        <Card flush>
          <div className="overflow-x-auto">
            <table className="ui-table min-w-[920px]">
              <thead>
                <tr>
                  <th className="w-10" />
                  <th>服务</th>
                  <th>本机目录</th>
                  <th>默认远端</th>
                  <th className="text-right">映射 / 变量</th>
                  <th className="w-px text-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {filteredProjects.map((p) => {
                  const expanded = expandedId === p.id
                  const arts = artifactsMap[p.id] || []
                  const envCount = p.default_env_vars?.length || 0
                  return (
                    <Fragment key={p.id}>
                      <tr id={`proj-${p.id}`} className={`transition-colors ${highlight === p.id ? '!bg-tone-info-soft' : expanded ? 'bg-surface' : ''}`}>
                        <td className="!pr-0">
                          <button type="button" aria-label={expanded ? '收起产物库' : '展开产物库'} onClick={() => toggleExpand(p.id)} className="ui-icon-btn h-7 w-7">
                            <ChevronRight className={`h-4 w-4 transition-transform duration-[var(--duration-base)] ${expanded ? 'rotate-90' : ''}`} />
                          </button>
                        </td>
                        <td>
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="font-medium text-ink">{p.name}</span>
                            <Tag mono>{p.slug}</Tag>
                            <ServiceTypeBadge type={p.service_type} />
                          </div>
                          {(depsByProject.get(p.id) || []).length > 0 && (
                            <div className="mt-1 flex flex-wrap items-center gap-1">
                              {(depsByProject.get(p.id) || []).map((d) => (
                                <button
                                  key={d.id}
                                  type="button"
                                  onClick={() => onOpenDeployment(d)}
                                  title={`前往部署实例：${d.host_name}${d.instance_name ? ` · ${d.instance_name}` : ''}（${d.remote_dir}）`}
                                  className="inline-flex items-center gap-1 rounded border border-hairline-soft bg-surface px-1.5 py-0.5 text-[11px] text-body hover:border-hairline hover:text-primary"
                                >
                                  <span className={`h-1.5 w-1.5 rounded-full ${d.runtime_status === 'running' ? 'bg-tone-ok' : d.runtime_status === 'stopped' || d.runtime_status === 'failed' ? 'bg-tone-error' : 'bg-muted-soft'}`} />
                                  {d.host_name}
                                  {d.instance_name && <span className="font-mono text-muted">{d.instance_name}</span>}
                                </button>
                              ))}
                            </div>
                          )}
                          {(p.description || p.service_type === 'docker') && (
                            <div className="mt-0.5 truncate text-[12px] text-muted">
                              {p.service_type === 'docker'
                                ? `Docker · ${p.default_docker_config?.deploy_mode || 'dockerfile'}${p.default_docker_config?.image ? ` · ${p.default_docker_config.image}` : ''}`
                                : p.description}
                            </div>
                          )}
                        </td>
                        <td className="max-w-[280px]">
                          <span className="block truncate font-mono text-[12px] text-muted" title={p.local_dir}>
                            {p.local_dir || '—'}
                          </span>
                        </td>
                        <td>
                          <span className="font-mono text-[12px] text-body">{p.default_remote_dir || '—'}</span>
                        </td>
                        <td className="whitespace-nowrap text-right font-mono text-[12px] tabular-nums text-muted">
                          {p.artifact_mappings?.length || 0} / {envCount}
                        </td>
                        <td>
                          <div className="flex items-center justify-end gap-1">
                            <button type="button" onClick={() => onOpenEnv(p)} className="ui-btn h-8">
                              <KeyRound className="h-3.5 w-3.5" /> 环境变量
                              {envCount > 0 && <span className="font-mono text-[11px] text-muted">{envCount}</span>}
                            </button>
                            <button type="button" onClick={() => toggleExpand(p.id)} className="ui-btn h-8">
                              <Archive className="h-3.5 w-3.5" /> 产物库
                            </button>
                            <RowMenu
                              items={[
                                { label: '编辑模板', icon: Edit2, onClick: () => openEdit(p) },
                                { label: '删除模板', icon: Trash2, danger: true, separator: true, onClick: () => remove(p) },
                              ]}
                            />
                          </div>
                        </td>
                      </tr>
                      {expanded && (
                        <tr className="hover:!bg-transparent">
                          <td colSpan={6} className="!p-0">
                            <div className="space-y-3 border-t border-hairline-soft bg-surface px-5 py-4">
                              <div className="flex flex-wrap items-center justify-between gap-2">
                                <div>
                                  <div className="text-[13px] font-semibold text-ink">本地版本化产物库</div>
                                  <div className="mt-0.5 text-[12px] text-muted">开发期也可以直接选历史稳定包发到新机器。</div>
                                </div>
                                <div className="flex flex-wrap items-center gap-1.5">
                                  {p.service_type !== 'legacy' && (
                                    <>
                                      <select
                                        value={buildPlatform}
                                        onChange={(e) => setBuildPlatform(e.target.value)}
                                        className="ui-input h-8 w-auto py-0 text-[12px]"
                                        title="构建目标平台（注入 TARGET_OS / TARGET_ARCH）"
                                      >
                                        <option value="amd64">Linux amd64</option>
                                        <option value="arm64">Linux arm64</option>
                                        <option value="darwin/arm64">macOS arm64 (Apple 芯片)</option>
                                        <option value="darwin/amd64">macOS amd64 (Intel)</option>
                                      </select>
                                      <button type="button" disabled={buildingProjId === p.id} onClick={() => buildArchiveOnly(p, buildPlatform, false)} className="ui-btn ui-btn-primary h-8">
                                        {buildingProjId === p.id ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Hammer className="h-3.5 w-3.5" />}
                                        构建并入库
                                      </button>
                                      <button
                                        type="button"
                                        disabled={buildingProjId === p.id}
                                        onClick={() => buildArchiveOnly(p, 'any', true)}
                                        className="ui-btn h-8"
                                        title="不运行构建命令，直接把本机目录按映射规则收集入库"
                                      >
                                        跳过构建直接收集
                                      </button>
                                    </>
                                  )}
                                  <button type="button" onClick={() => setPickerTarget({ kind: 'import_artifact', projectId: p.id })} className="ui-btn h-8">
                                    <FolderOpen className="h-3.5 w-3.5" /> 选本机目录 / 文件
                                  </button>
                                  <label className="ui-btn h-8 cursor-pointer">
                                    <Upload className="h-3.5 w-3.5" /> 上传文件
                                    <input
                                      type="file"
                                      className="hidden"
                                      onChange={(e) => {
                                        const f = e.target.files?.[0]
                                        if (f) uploadArtifact(p.id, f)
                                        e.target.value = ''
                                      }}
                                    />
                                  </label>
                                </div>
                              </div>

                              {buildLogProjId === p.id && buildLogs.length > 0 && (
                                <div className="ui-code overflow-hidden rounded-md border border-hairline">
                                  <div className="flex items-center justify-between border-b border-hairline-soft px-3 py-1.5 text-[12px]">
                                    <span className={buildLogFailed ? 'font-medium text-tone-error' : 'text-muted'}>
                                      {buildingProjId === p.id ? '正在执行…' : buildLogFailed ? '构建 / 打包失败（完整日志如下）' : '执行日志'}
                                    </span>
                                    {buildingProjId !== p.id && (
                                      <button type="button" onClick={() => setBuildLogProjId(null)} className="text-muted hover:text-ink">
                                        关闭日志
                                      </button>
                                    )}
                                  </div>
                                  <pre className="max-h-56 overflow-y-auto whitespace-pre-wrap p-3 font-mono text-[12px] leading-relaxed text-body">{buildLogs.join('\n')}</pre>
                                </div>
                              )}

                              {arts.length === 0 ? (
                                <div className="rounded-md border border-dashed border-hairline py-6 text-center text-[13px] text-muted">暂无本地归档包</div>
                              ) : (
                                <ul className="divide-y divide-hairline-soft overflow-hidden rounded-md border border-hairline bg-canvas">
                                  {arts.map((a) => (
                                    <li key={a.id} className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5">
                                      <div className="min-w-0">
                                        <div className="flex flex-wrap items-center gap-1.5">
                                          <span className="font-mono text-[13px] font-medium text-ink">{a.version}</span>
                                          <Tag mono>{a.arch}</Tag>
                                          <Tag>{a.source_type}</Tag>
                                          {a.pinned && <Pill tone="warn">稳定交付版</Pill>}
                                        </div>
                                        <div className="mt-0.5 text-[12px] text-muted">
                                          {a.notes || a.git_commit || '无备注'} · {formatBytes(a.size_bytes)} · {formatTime(a.created_at)}
                                        </div>
                                      </div>
                                      <div className="flex items-center gap-1">
                                        <button type="button" onClick={() => togglePin(a)} className="ui-btn ui-btn-ghost h-7 px-2 text-[12px]">
                                          <Pin className="h-3 w-3" /> {a.pinned ? '取消稳定版' : '标为稳定版'}
                                        </button>
                                        <button type="button" aria-label="删除产物" onClick={() => deleteArtifact(a)} className="ui-icon-btn h-7 w-7 hover:!text-tone-error">
                                          <Trash2 className="h-3.5 w-3.5" />
                                        </button>
                                      </div>
                                    </li>
                                  ))}
                                </ul>
                              )}
                            </div>
                          </td>
                        </tr>
                      )}
                    </Fragment>
                  )
                })}
              </tbody>
            </table>
          </div>
        </Card>
      )}

      {/* Create/Edit Service Modal */}
      {modalOpen && (
        <div className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-4" {...projectForm.formProps}>
          <form onSubmit={save} className="flex max-h-[90vh] w-full max-w-3xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
            <div className="flex shrink-0 items-center justify-between border-b border-hairline-soft px-5 py-3.5">
              <span className="font-semibold text-ink">{editing ? '编辑服务模板' : '新建服务模板'}</span>
              <button type="button" onClick={() => setModalOpen(false)} className="text-muted hover:text-ink">
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5 text-xs">
              <div>
                <label className="ui-label">服务类型预设（点击自动填入推荐构建与映射模板）</label>
                <div className="grid grid-cols-2 gap-2 sm:grid-cols-5">
                  {[
                    { id: 'binary', label: 'Go/Rust 二进制' },
                    { id: 'frontend', label: '前端静态 + Caddy' },
                    { id: 'script', label: 'Python / Node' },
                    { id: 'docker', label: 'Docker / Compose' },
                    { id: 'legacy', label: '纳管存量老服务' },
                  ].map((t) => (
                    <button
                      type="button"
                      key={t.id}
                      onClick={() => applyPreset(t.id as any)}
                      className={`h-9 rounded-lg border px-3 font-medium transition ${
                        form.service_type === t.id
                          ? 'border-hairline-strong bg-tone-info-soft text-tone-info'
                          : 'border-hairline bg-surface text-muted hover:text-ink'
                      }`}
                    >
                      {t.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-2">
                <div>
                  <label className="ui-label">服务名称 *</label>
                  <input
                    required
                    value={form.name || ''}
                    onChange={(e) => setForm({ ...form, name: e.target.value })}
                    placeholder="如：订单后端 API / 管理后台前端"
                    className="ui-input"
                  />
                </div>
                <div>
                  <label className="ui-label">英文标识 Slug（用于目录名、systemd 与 Caddy 文件名）</label>
                  <input
                    value={form.slug || ''}
                    onChange={(e) => setForm({ ...form, slug: e.target.value })}
                    placeholder="留空自动生成，如 order-api"
                    className="ui-input font-mono"
                  />
                </div>
              </div>

              {form.service_type !== 'legacy' && (
                <>
                  <div>
                    <label className="ui-label">本机项目所在目录（任意路径，无需移动项目；Docker 镜像模式可留空）</label>
                    <div className="flex gap-2">
                      <input
                        value={form.local_dir || ''}
                        onChange={(e) => setForm({ ...form, local_dir: e.target.value })}
                        placeholder="/Users/tp/work/my-project"
                        className="ui-input flex-1 font-mono"
                      />
                      <button
                        type="button"
                        onClick={() => setPickerTarget({ kind: 'local_dir' })}
                        className="ui-btn ui-btn-lg shrink-0 whitespace-nowrap"
                      >
                        <FolderOpen className="h-3.5 w-3.5" /> 选目录
                      </button>
                      <button
                        type="button"
                        disabled={!form.local_dir}
                        onClick={() => form.local_dir && autoDetectLocalDir(form.local_dir)}
                        className="ui-btn ui-btn-lg shrink-0 whitespace-nowrap disabled:opacity-40"
                        title="扫描该目录自动填充构建命令、映射清单与启动命令"
                      >
                        <Sparkles className="h-3.5 w-3.5" /> 智能填充
                      </button>
                    </div>
                  </div>

                  {form.service_type !== 'docker' && (
                    <div>
                      <label className="ui-label">
                        本地构建命令（可选，自动注入 <code className="text-tone-info">${'{TARGET_OS}'}</code> 和 <code className="text-tone-info">${'{TARGET_ARCH}'}</code>）
                      </label>
                      <input
                        value={form.build_command || ''}
                        onChange={(e) => setForm({ ...form, build_command: e.target.value })}
                        placeholder="例如：CGO_ENABLED=0 GOOS=${TARGET_OS} GOARCH=${TARGET_ARCH} go build -o dist/server ."
                        className="ui-input font-mono"
                      />
                    </div>
                  )}

                  {/* Multi-folder Artifact Mapping */}
                  <div className="space-y-2 rounded-lg border border-hairline-soft bg-surface p-3.5">
                    <div className="flex items-center justify-between">
                      <div>
                        <div className="font-medium text-ink">要上传的文件提取与映射清单（支持跨文件夹绝对路径）</div>
                        <div className="text-[12px] text-muted">源路径可写相对路径（如 dist/server）或本机任意其他文件夹的绝对路径</div>
                      </div>
                      <button
                        type="button"
                        onClick={() =>
                          setForm({
                            ...form,
                            artifact_mappings: [...mappings, { source: '', target: '.', executable: false }],
                          })
                        }
                        className="ui-btn h-7 px-2.5 text-[12px]"
                      >
                        <Plus className="h-3 w-3" /> 添加路径映射
                      </button>
                    </div>
                    {mappings.map((m: ArtifactMapping, idx: number) => (
                      <div key={idx} className="flex flex-wrap items-center gap-2">
                        <div className="flex min-w-[200px] flex-1 gap-1">
                          <input
                            value={m.source}
                            onChange={(e) => {
                              const next = [...mappings]
                              next[idx] = { ...m, source: e.target.value }
                              setForm({ ...form, artifact_mappings: next })
                            }}
                            placeholder="本机源路径（如 dist 或 /other/path）"
                            className="ui-input flex-1 font-mono"
                          />
                          <button
                            type="button"
                            onClick={() => setPickerTarget({ kind: 'mapping', index: idx })}
                            className="ui-icon-btn h-9 w-9"
                            title="浏览选择路径"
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
                            setForm({ ...form, artifact_mappings: next })
                          }}
                          placeholder="远端相对路径（如 server 或 .）"
                          className="ui-input w-40 font-mono"
                        />
                        <label className="flex items-center gap-1 text-[12px] text-muted">
                          <input
                            type="checkbox"
                            checked={m.executable}
                            onChange={(e) => {
                              const next = [...mappings]
                              next[idx] = { ...m, executable: e.target.checked }
                              setForm({ ...form, artifact_mappings: next })
                            }}
                            className=""
                          />
                          +x
                        </label>
                        <button
                          type="button"
                          onClick={() => setForm({ ...form, artifact_mappings: mappings.filter((_, i) => i !== idx) })}
                          className="p-1 text-muted hover:text-tone-error"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    ))}
                  </div>

                  <div>
                    <label className="ui-label">目录打包忽略规则（逗号分隔）</label>
                    <input
                      value={ignoresText}
                      onChange={(e) => setIgnoresText(e.target.value)}
                      className="ui-input font-mono"
                    />
                  </div>
                </>
              )}

              <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-2">
                <div>
                  <label className="ui-label">默认远端部署目录</label>
                  <input
                    value={form.default_remote_dir || ''}
                    onChange={(e) => setForm({ ...form, default_remote_dir: e.target.value })}
                    placeholder="留空默认 /opt/dashbord/apps/<slug>"
                    className="ui-input font-mono"
                  />
                </div>
                <div>
                  <label className="ui-label">默认启动命令（systemd ExecStart / launchd 入口）</label>
                  <input
                    value={form.default_exec_start || ''}
                    onChange={(e) => setForm({ ...form, default_exec_start: e.target.value })}
                    placeholder="如 ./server 或 uv run main.py"
                    className="ui-input font-mono"
                  />
                </div>
              </div>

              <div className="grid grid-cols-12 items-end gap-3">
                <div className="col-span-9">
                  <label className="ui-label">远端解压后钩子命令（可选，如 uv sync / pnpm install --prod）</label>
                  <input
                    value={form.post_extract_cmd || ''}
                    onChange={(e) => setForm({ ...form, post_extract_cmd: e.target.value })}
                    placeholder="解压新版本后在版本目录内执行，留空则跳过"
                    className="ui-input font-mono"
                  />
                </div>
                <div className="col-span-3">
                  <label className="ui-label">保留远端版本数</label>
                  <input
                    type="number"
                    min={1}
                    max={30}
                    value={form.keep_releases ?? 5}
                    onChange={(e) => setForm({ ...form, keep_releases: Number(e.target.value) || 5 })}
                    className="ui-input font-mono"
                  />
                </div>
              </div>

              {form.service_type === 'docker' && (
                <DockerConfigFields
                  value={form.default_docker_config || defaultDockerConfig()}
                  onChange={(next) => setForm({ ...form, default_docker_config: next })}
                />
              )}

              <EnvVarsEditor
                title="服务默认环境变量（加密落盘，所有实例默认继承并支持单机覆盖）"
                subtitle="部署时自动与实例专属变量合并并写入远端 shared/.env（systemd 与 Docker 均可直接读取）"
                value={form.default_env_vars || []}
                onChange={(next) => setForm({ ...form, default_env_vars: next })}
              />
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
                保存服务模板
              </button>
            </div>
          </form>
        </div>
      )}

      <FolderPickerModal
        open={pickerTarget !== null}
        initialPath={pickerTarget?.kind === 'import_artifact' ? '' : form.local_dir}
        allowFile={pickerTarget?.kind === 'mapping' || pickerTarget?.kind === 'import_artifact'}
        title={
          pickerTarget?.kind === 'local_dir'
            ? '选择本机项目文件夹'
            : pickerTarget?.kind === 'import_artifact'
            ? '选择要直接入库的本机目录或文件（免手动压缩）'
            : '选择要提取的文件或文件夹'
        }
        onClose={() => setPickerTarget(null)}
        onSelect={(chosen) => {
          if (!pickerTarget) return
          if (pickerTarget.kind === 'local_dir') {
            setForm((prev) => ({ ...prev, local_dir: chosen }))
            if (!editing) {
              autoDetectLocalDir(chosen)
            }
          } else if (pickerTarget.kind === 'import_artifact') {
            importLocalPath(pickerTarget.projectId, chosen)
          } else {
            const next = [...(form.artifact_mappings || [])]
            next[pickerTarget.index] = { ...next[pickerTarget.index], source: chosen }
            setForm((prev) => ({ ...prev, artifact_mappings: next }))
          }
        }}
      />
    </div>
  )
}

function ServiceTypeBadge({ type }: { type: string }) {
  const label: Record<string, string> = { binary: '二进制', frontend: '前端静态', script: 'Python / Node', docker: 'Docker', legacy: '存量纳管' }
  return <Tag>{label[type] || type}</Tag>
}
