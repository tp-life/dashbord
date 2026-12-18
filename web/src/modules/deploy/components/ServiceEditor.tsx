import { useEffect, useState } from 'react'
import { FolderOpen, Loader2, Plus, Sparkles, Trash2, X } from 'lucide-react'
import { api } from '../../../api'
import { EnvVarsEditor } from '../../../components/EnvVarsEditor'
import { useFormGuard } from '../../../hooks/useFormGuard'
import type { ArtifactMapping, DockerConfig, Project } from '../../../types'
import { Tag } from '../../../ui/kit'
import { defaultDockerConfig, DockerConfigFields } from './DockerConfigFields'
import { FolderPickerModal } from './FolderPickerModal'
import { IgnorePatternsEditor } from './IgnorePatternsEditor'
import { normalizeSharedPaths, SharedPathsEditor } from './SharedDirsEditor'
import { ModalShell } from '../../../ui/modal'

export const PRESETS: Record<string, Partial<Project>> = {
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

export const emptyProject = (): Partial<Project> => ({
  name: '',
  slug: '',
  service_type: 'binary',
  description: '',
  local_dir: '',
  build_command: PRESETS.binary.build_command,
  artifact_mappings: [{ source: 'dist/server', target: 'server', executable: true }],
  ignore_patterns: ['.git', 'node_modules', '.venv', '__pycache__', '.DS_Store'],
  shared_paths: [],
  default_remote_dir: '',
  default_exec_start: './server',
  post_extract_cmd: '',
  keep_releases: 5,
  default_env_vars: [],
  default_docker_config: defaultDockerConfig(),
})

type Mode = 'create' | 'edit' | 'enable'
const TITLE: Record<Mode, string> = { create: '新建服务', edit: '编辑部署配置', enable: '配置部署' }

/**
 * Deploy configuration of a project (service type, build, artifact mapping, remote start command,
 * default env vars, Docker). create: a new service without a code repository; edit: an existing
 * deploy project; enable: turns a code project into a deploy project (prefilled by detection).
 */
export function ServiceEditorModal({
  mode,
  project,
  onClose,
  onSaved,
  onNotify,
}: {
  mode: Mode
  project?: Partial<Project> & { id?: string }
  onClose: () => void
  onSaved: (p: Project) => void
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const [form, setForm] = useState<Partial<Project>>(() => {
    if (mode === 'edit' && project) return { ...project }
    const init = emptyProject()
    if (mode === 'enable' && project) return { ...init, name: project.name || '', slug: project.slug || '', description: project.description || '', local_dir: project.local_dir || '' }
    return init
  })
  const [saving, setSaving] = useState(false)
  const [pickerTarget, setPickerTarget] = useState<{ kind: 'local_dir' } | { kind: 'mapping'; index: number } | null>(null)
  const [ignorePickerOpen, setIgnorePickerOpen] = useState(false)
  const [sharedPickerOpen, setSharedPickerOpen] = useState(false)
  const projectForm = useFormGuard(true, onClose, pickerTarget === null && !ignorePickerOpen && !sharedPickerOpen && !saving)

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

  const autoDetectLocalDir = async (dirPath: string, quiet = false) => {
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
      if (!quiet) onNotify(`已自动识别：${res.framework}`)
    } catch (e: any) {
      if (!quiet) onNotify('自动识别失败: ' + e.message, true)
    }
  }
  // Enabling deploy on a code project: fill the form from the project directory.
  useEffect(() => {
    if (mode === 'enable' && project?.local_dir) autoDetectLocalDir(project.local_dir, true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    try {
      const payload = {
        ...form,
        ignore_patterns: (form.ignore_patterns || []).map((s) => s.trim()).filter(Boolean),
        shared_paths: normalizeSharedPaths(form.shared_paths || []),
      }
      let saved: Project
      if (mode === 'create') {
        saved = await api<Project>('/api/projects', { method: 'POST', body: JSON.stringify(payload) })
        onNotify('已创建服务')
      } else {
        saved = await api<Project>(`/api/projects/${project!.id}`, { method: 'PUT', body: JSON.stringify(payload) })
        if (mode === 'enable') {
          await api(`/api/projects-hub/${encodeURIComponent(project!.id!)}/meta`, { method: 'PUT', body: JSON.stringify({ kind: 'deploy' }) })
          onNotify('已启用部署')
        } else onNotify('部署配置已更新')
      }
      onSaved(saved)
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSaving(false)
    }
  }

  const mappings = form.artifact_mappings || []

  return (
    <>
    <ModalShell overlayProps={projectForm.formProps}>
      <form onSubmit={save} className="flex max-h-[90vh] w-full max-w-3xl flex-col overflow-hidden rounded-lg border border-hairline bg-canvas shadow-2xl">
        <div className="flex shrink-0 items-center justify-between border-b border-hairline-soft px-5 py-3.5">
          <span className="font-semibold text-ink">{TITLE[mode]}</span>
          <button type="button" onClick={onClose} className="text-muted hover:text-ink" aria-label="关闭">
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="min-h-0 flex-1 space-y-4 overflow-y-auto p-5 text-xs">
          <div>
            <label className="ui-label">服务类型预设（点击自动填入推荐构建与映射模板）</label>
            <div className="grid grid-cols-2 gap-2 sm:grid-cols-5">
              {[
                { id: 'binary', label: '二进制 / 单文件' },
                { id: 'frontend', label: '前端 / 静态文件' },
                { id: 'script', label: 'Node / Python / 目录' },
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
                <label className="ui-label">本机目录或单个文件（支持二进制文件、编译后的 dist 目录，无需 Git；Docker 镜像模式可留空）</label>
                <div className="flex gap-2">
                  <input
                    value={form.local_dir || ''}
                    onChange={(e) => setForm({ ...form, local_dir: e.target.value })}
                    placeholder="/path/to/my-binary 或 /path/to/node-app/dist"
                    className="ui-input flex-1 font-mono"
                  />
                  <button
                    type="button"
                    onClick={() => setPickerTarget({ kind: 'local_dir' })}
                    className="ui-btn ui-btn-lg shrink-0 whitespace-nowrap"
                  >
                    <FolderOpen className="h-3.5 w-3.5" /> 选目录 / 文件
                  </button>
                  <button
                    type="button"
                    disabled={!form.local_dir}
                    onClick={() => form.local_dir && autoDetectLocalDir(form.local_dir)}
                    className="ui-btn ui-btn-lg shrink-0 whitespace-nowrap disabled:opacity-40"
                    title="识别该路径并自动填充构建命令、映射清单与启动命令"
                  >
                    <Sparkles className="h-3.5 w-3.5" /> 智能填充
                  </button>
                </div>
              </div>

              {form.service_type !== 'docker' && (
                <div>
                  <label className="ui-label">
                    本地构建命令（留空则不构建，直接上传本机文件/目录；自动注入 <code className="text-tone-info">${'{TARGET_OS}'}</code> 和 <code className="text-tone-info">${'{TARGET_ARCH}'}</code>）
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

              <IgnorePatternsEditor
                value={form.ignore_patterns || []}
                onChange={(next) => setForm({ ...form, ignore_patterns: next })}
                localDir={form.local_dir || ''}
                onPickerOpenChange={setIgnorePickerOpen}
                onNotify={onNotify}
              />

              <SharedPathsEditor
                title="服务默认初始化与受保护配置规则（所有部署实例默认继承）"
                value={form.shared_paths || []}
                onChange={(next) => setForm({ ...form, shared_paths: next })}
                localDir={form.local_dir || ''}
                onPickerOpenChange={setSharedPickerOpen}
                onNotify={onNotify}
              />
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
          <button type="button" onClick={onClose} className="inline-flex h-9 items-center rounded-lg px-3.5 text-xs text-muted hover:bg-surface-strong">
            取消
          </button>
          <button
            type="submit"
            disabled={saving}
            className="ui-btn ui-btn-primary"
          >
            {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
            {mode === 'enable' ? '保存并启用部署' : '保存'}
          </button>
        </div>
      </form>
    </ModalShell>
      <FolderPickerModal
        open={pickerTarget !== null}
        initialPath={form.local_dir}
        allowFile
        title={pickerTarget?.kind === 'local_dir' ? '选择本机项目目录或单个文件（二进制 / dist）' : '选择要提取的文件或文件夹'}
        onClose={() => setPickerTarget(null)}
        onSelect={(chosen) => {
          if (!pickerTarget) return
          if (pickerTarget.kind === 'local_dir') {
            setForm((prev) => ({ ...prev, local_dir: chosen }))
            if (mode !== 'edit') autoDetectLocalDir(chosen)
          } else {
            const next = [...(form.artifact_mappings || [])]
            next[pickerTarget.index] = { ...next[pickerTarget.index], source: chosen }
            setForm((prev) => ({ ...prev, artifact_mappings: next }))
          }
        }}
      />
    </>
  )
}

export function ServiceTypeBadge({ type }: { type: string }) {
  const label: Record<string, string> = { binary: '二进制', frontend: '前端静态', script: 'Python / Node', docker: 'Docker', legacy: '存量纳管' }
  return <Tag>{label[type] || type}</Tag>
}
