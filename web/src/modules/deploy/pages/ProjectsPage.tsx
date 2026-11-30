import { useMemo, useState } from 'react'
import {
  Archive,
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
import { useEscape } from '../../../hooks/useEscape'
import type { Artifact, ArtifactMapping, Deployment, DockerConfig, Project } from '../../../types'

interface Props {
  projects: Project[]
  deployments: Deployment[]
  onRefresh: () => void
  onOpenEnv: (p: Project) => void
  onRequestConfirm: (state: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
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

export function ProjectsPage({ projects, deployments, onRefresh, onOpenEnv, onRequestConfirm, onNotify }: Props) {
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
  const [buildLogProjId, setBuildLogProjId] = useState<string | null>(null)
  const [buildLogFailed, setBuildLogFailed] = useState(false)
  const [buildLogs, setBuildLogs] = useState<string[]>([])

  useEscape(modalOpen && pickerTarget === null && !saving, () => setModalOpen(false))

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
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <h1 className="text-xl font-semibold tracking-tight text-slate-100">服务模板与本地产物仓库</h1>
          <p className="mt-1 text-xs text-slate-400">
            每个服务原地绑定本机文件夹，支持默认环境变量加密存储、Docker 配置模板，并在 <code className="text-slate-300">~/.dashbord/artifacts/</code> 归档稳定版
          </p>
        </div>
        <button
          onClick={openCreate}
          className="inline-flex h-9 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg bg-indigo-600 px-3.5 text-xs font-medium text-white shadow hover:bg-indigo-500"
        >
          <Plus className="h-4 w-4" /> 新建服务模板
        </button>
      </div>

      {projects.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="relative min-w-[240px] flex-1 max-w-md">
            <Search className="pointer-events-none absolute left-3 top-2.5 h-4 w-4 text-slate-500" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="搜索服务名称、Slug 或本机目录路径..."
              className="ui-input pl-9"
            />
          </div>
          <div className="flex flex-wrap items-center gap-1.5 text-xs">
            {[
              { id: 'all', label: '全部类型' },
              { id: 'binary', label: '二进制' },
              { id: 'docker', label: 'Docker' },
              { id: 'frontend', label: '前端静态' },
              { id: 'script', label: 'Python/Node' },
              { id: 'legacy', label: '存量纳管' },
            ].map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => setTypeFilter(t.id)}
                className={`rounded-lg px-2.5 py-1.5 font-medium transition ${
                  typeFilter === t.id ? 'bg-indigo-600 text-white' : 'bg-slate-900 text-slate-400 hover:text-slate-200'
                }`}
              >
                {t.label}
              </button>
            ))}
          </div>
        </div>
      )}

      {projects.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-slate-800 bg-slate-900/40 p-12 text-center text-sm text-slate-400">
          暂无服务模板。点击右上角「新建服务模板」，选择你的本机项目文件夹即可开始。
        </div>
      ) : filteredProjects.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-slate-800 bg-slate-900/40 p-10 text-center text-xs text-slate-500">
          无匹配的服务模板
        </div>
      ) : (
        <div className="space-y-3">
          {filteredProjects.map((p) => {
            const expanded = expandedId === p.id
            const arts = artifactsMap[p.id] || []
            return (
              <div key={p.id} className="ui-card overflow-hidden">
                <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3.5">
                  <div className="flex min-w-0 flex-1 items-center gap-3">
                    <button
                      onClick={() => toggleExpand(p.id)}
                      className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg text-slate-400 hover:bg-slate-800 hover:text-slate-100"
                    >
                      {expanded ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}
                    </button>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="truncate font-semibold text-slate-100">{p.name}</span>
                        <span className="shrink-0 rounded bg-slate-800 px-1.5 py-0.5 font-mono text-[12px] text-slate-400">{p.slug}</span>
                        <ServiceTypeBadge type={p.service_type} />
                      </div>
                      <div className="mt-1 flex flex-wrap gap-x-4 gap-y-0.5 font-mono text-[12px] text-slate-400">
                        {p.local_dir && <span className="break-all">本机目录: {p.local_dir}</span>}
                        <span className="break-all">默认远端: {p.default_remote_dir}</span>
                        <span className="shrink-0">映射规则: {p.artifact_mappings?.length || 0} 条</span>
                        <span className="shrink-0 text-amber-300/90">默认变量: {p.default_env_vars?.length || 0} 项</span>
                        {p.service_type === 'docker' && (
                          <span className="shrink-0 text-sky-300">
                            Docker: {p.default_docker_config?.deploy_mode || 'dockerfile'}
                            {p.default_docker_config?.image ? ` (${p.default_docker_config.image})` : ''}
                          </span>
                        )}
                      </div>
                    </div>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    <button
                      onClick={() => onOpenEnv(p)}
                      className="inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded-lg border px-2.5 text-xs font-medium border-hairline bg-canvas text-body shadow-xs hover:border-hairline-strong hover:bg-surface hover:text-ink"
                    >
                      <KeyRound className="h-3.5 w-3.5" /> 环境变量
                      {(p.default_env_vars?.length || 0) > 0 && (
                        <span className="rounded bg-amber-500/20 px-1 font-mono text-[11px]">{p.default_env_vars.length}</span>
                      )}
                    </button>
                    <button
                      onClick={() => toggleExpand(p.id)}
                      className="inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded-lg border border-slate-700 bg-slate-800 px-2.5 text-xs font-medium text-slate-200 hover:bg-slate-700"
                    >
                      <Archive className="h-3.5 w-3.5 text-indigo-400" /> 本地产物库
                    </button>
                    <button
                      onClick={() => openEdit(p)}
                      title="编辑模板"
                      className="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-slate-700/80 bg-slate-800/70 text-slate-400 hover:bg-slate-700 hover:text-slate-100"
                    >
                      <Edit2 className="h-3.5 w-3.5" />
                    </button>
                    <button
                      onClick={() => remove(p)}
                      title="删除模板"
                      className="inline-flex h-8 w-8 items-center justify-center rounded-lg border border-slate-700/80 bg-slate-800/70 text-slate-400 hover:border-rose-500/40 hover:bg-rose-500/10 hover:text-rose-400"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>

                {expanded && (
                  <div className="space-y-3 border-t border-slate-800 bg-slate-950/60 p-4">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="text-xs font-medium text-slate-300">本地版本化产物库（开发半成品期也可直接选历史稳定包推新机）</span>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {p.service_type !== 'legacy' && (
                          <>
                            <button
                              disabled={buildingProjId === p.id}
                              onClick={() => buildArchiveOnly(p, 'amd64', false)}
                              className="inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded-lg border border-indigo-500/40 bg-indigo-500/15 px-2.5 text-xs font-medium text-indigo-300 hover:bg-indigo-500/25 disabled:opacity-50"
                            >
                              {buildingProjId === p.id ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Hammer className="h-3.5 w-3.5" />}
                              执行构建并入库
                            </button>
                            <button
                              disabled={buildingProjId === p.id}
                              onClick={() => buildArchiveOnly(p, 'any', true)}
                              className="inline-flex h-8 items-center gap-1 whitespace-nowrap rounded-lg border px-2.5 text-xs font-medium disabled:opacity-50 border-hairline bg-canvas text-body shadow-xs hover:border-hairline-strong hover:bg-surface hover:text-ink"
                              title="不运行构建命令，直接把本机目录按映射规则收集入库"
                            >
                              跳过构建直接收集目录
                            </button>
                          </>
                        )}
                        <button
                          type="button"
                          onClick={() => setPickerTarget({ kind: 'import_artifact', projectId: p.id })}
                          className="inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded-lg border border-slate-700 bg-slate-800 px-2.5 text-xs font-medium text-slate-200 hover:bg-slate-700"
                        >
                          <FolderOpen className="h-3.5 w-3.5 text-amber-400" />
                          选本机目录/文件入库
                        </button>
                        <label className="inline-flex h-8 cursor-pointer items-center gap-1.5 whitespace-nowrap rounded-lg border border-slate-700 bg-slate-800 px-2.5 text-xs font-medium text-slate-300 hover:bg-slate-700">
                          <Upload className="h-3.5 w-3.5 text-slate-400" />
                          上传单个文件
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
                      <div className={`overflow-hidden rounded-lg border ${buildLogFailed ? 'border-rose-500/50' : 'border-slate-800'} ui-code`}>
                        <div className="flex items-center justify-between border-b border-slate-800 px-3 py-1.5 text-[12px]">
                          <span className={buildLogFailed ? 'font-medium text-rose-400' : 'text-slate-400'}>
                            {buildingProjId === p.id ? '正在执行...' : buildLogFailed ? '构建/打包失败（完整日志如下）' : '执行日志'}
                          </span>
                          {buildingProjId !== p.id && (
                            <button
                              type="button"
                              onClick={() => setBuildLogProjId(null)}
                              className="text-slate-500 hover:text-slate-200"
                            >
                              关闭日志
                            </button>
                          )}
                        </div>
                        <pre className="max-h-56 overflow-y-auto p-3 font-mono text-[12px] leading-relaxed text-slate-300 whitespace-pre-wrap">
                          {buildLogs.join('\n')}
                        </pre>
                      </div>
                    )}

                    {arts.length === 0 ? (
                      <div className="rounded-lg border border-dashed border-slate-800 py-6 text-center text-xs text-slate-500">
                        暂无本地归档包
                      </div>
                    ) : (
                      <div className="divide-y divide-slate-800/70 rounded-lg border border-slate-800 bg-slate-900/50">
                        {arts.map((a) => (
                          <div key={a.id} className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 text-xs">
                            <div>
                              <div className="flex items-center gap-2 font-mono">
                                <span className="font-medium text-slate-200">{a.version}</span>
                                <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[11px] text-slate-400">{a.arch}</span>
                                <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[11px] text-slate-400">{a.source_type}</span>
                                {a.pinned && (
                                  <span className="rounded bg-amber-500/20 px-1.5 py-0.5 text-[11px] text-amber-300">★ 稳定交付版</span>
                                )}
                              </div>
                              <div className="mt-0.5 text-[12px] text-slate-500">
                                {a.notes || a.git_commit || '无备注'} · {formatBytes(a.size_bytes)} · {formatTime(a.created_at)}
                              </div>
                            </div>
                            <div className="flex items-center gap-1.5">
                              <button
                                onClick={() => togglePin(a)}
                                className={`rounded border px-2 py-1 text-[12px] ${
                                  a.pinned
                                    ? 'border-amber-500/40 bg-amber-500/15 text-amber-300'
                                    : 'border-slate-700 bg-slate-800 text-slate-400 hover:text-amber-300'
                                }`}
                              >
                                <Pin className="mr-1 inline h-3 w-3" />
                                {a.pinned ? '取消星标' : '标为稳定版'}
                              </button>
                              <button onClick={() => deleteArtifact(a)} className="rounded p-1.5 text-slate-500 hover:text-rose-400">
                                <Trash2 className="h-3.5 w-3.5" />
                              </button>
                            </div>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}

      {/* Create/Edit Service Modal */}
      {modalOpen && (
        <div className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-4">
          <form onSubmit={save} className="flex max-h-[90vh] w-full max-w-3xl flex-col overflow-hidden rounded-xl border border-slate-700 bg-slate-900 shadow-2xl">
            <div className="flex shrink-0 items-center justify-between border-b border-slate-800 px-5 py-3.5">
              <span className="font-semibold text-slate-100">{editing ? '编辑服务模板' : '新建服务模板'}</span>
              <button type="button" onClick={() => setModalOpen(false)} className="text-slate-400 hover:text-slate-100">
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
                          ? 'border-indigo-500 bg-indigo-500/15 text-indigo-300'
                          : 'border-slate-700 bg-slate-950 text-slate-400 hover:text-slate-200'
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
                        className="inline-flex h-9 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border border-indigo-500/40 bg-indigo-500/15 px-3 text-indigo-300 hover:bg-indigo-500/25"
                      >
                        <FolderOpen className="h-3.5 w-3.5" /> 选目录
                      </button>
                      <button
                        type="button"
                        disabled={!form.local_dir}
                        onClick={() => form.local_dir && autoDetectLocalDir(form.local_dir)}
                        className="inline-flex h-9 shrink-0 items-center gap-1 whitespace-nowrap rounded-lg border px-3 disabled:opacity-40 border-hairline bg-canvas text-body shadow-xs hover:border-hairline-strong hover:bg-surface hover:text-ink"
                        title="扫描该目录自动填充构建命令、映射清单与启动命令"
                      >
                        <Sparkles className="h-3.5 w-3.5" /> 智能填充
                      </button>
                    </div>
                  </div>

                  {form.service_type !== 'docker' && (
                    <div>
                      <label className="ui-label">
                        本地构建命令（可选，自动注入 <code className="text-indigo-300">${'{TARGET_OS}'}</code> 和 <code className="text-indigo-300">${'{TARGET_ARCH}'}</code>）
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
                  <div className="space-y-2 rounded-xl border border-slate-800 bg-slate-950/60 p-3.5">
                    <div className="flex items-center justify-between">
                      <div>
                        <div className="font-medium text-slate-200">要上传的文件提取与映射清单（支持跨文件夹绝对路径）</div>
                        <div className="text-[12px] text-slate-500">源路径可写相对路径（如 dist/server）或本机任意其他文件夹的绝对路径</div>
                      </div>
                      <button
                        type="button"
                        onClick={() =>
                          setForm({
                            ...form,
                            artifact_mappings: [...mappings, { source: '', target: '.', executable: false }],
                          })
                        }
                        className="inline-flex h-7 items-center gap-1 rounded-md border border-slate-700 bg-slate-800 px-2.5 text-[12px] text-slate-200 hover:bg-slate-700"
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
                            className="inline-flex h-9 w-9 items-center justify-center rounded-lg border border-slate-700 bg-slate-800 text-slate-300 hover:text-indigo-300"
                            title="浏览选择路径"
                          >
                            <FolderOpen className="h-3.5 w-3.5" />
                          </button>
                        </div>
                        <span className="text-slate-500">→</span>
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
                        <label className="flex items-center gap-1 text-[12px] text-slate-400">
                          <input
                            type="checkbox"
                            checked={m.executable}
                            onChange={(e) => {
                              const next = [...mappings]
                              next[idx] = { ...m, executable: e.target.checked }
                              setForm({ ...form, artifact_mappings: next })
                            }}
                            className="accent-indigo-500"
                          />
                          +x
                        </label>
                        <button
                          type="button"
                          onClick={() => setForm({ ...form, artifact_mappings: mappings.filter((_, i) => i !== idx) })}
                          className="p-1 text-slate-500 hover:text-rose-400"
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
                  <label className="ui-label">默认启动命令（systemd ExecStart）</label>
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
  const map: Record<string, { label: string; cls: string }> = {
    binary: { label: '二进制服务', cls: 'bg-indigo-500/15 text-indigo-300' },
    frontend: { label: '前端静态', cls: 'bg-cyan-500/15 text-cyan-300' },
    script: { label: 'Python/Node', cls: 'bg-emerald-500/15 text-emerald-300' },
    docker: { label: 'Docker 容器', cls: 'bg-sky-500/15 text-sky-300' },
    legacy: { label: '存量纳管', cls: 'bg-amber-500/15 text-amber-300' },
  }
  const info = map[type] || { label: type, cls: 'bg-slate-800 text-slate-300' }
  return <span className={`rounded px-1.5 py-0.5 text-[11px] font-medium ${info.cls}`}>{info.label}</span>
}
