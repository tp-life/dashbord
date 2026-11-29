import { Container } from 'lucide-react'
import type { DockerConfig } from '../../../types'

interface Props {
  value: DockerConfig
  onChange: (next: DockerConfig) => void
  compact?: boolean
}

export const defaultDockerConfig = (): DockerConfig => ({
  deploy_mode: 'dockerfile',
  image: '',
  dockerfile: 'Dockerfile',
  compose_file: 'docker-compose.yml',
  container_name: '',
  ports: [],
  volumes: [],
  network: '',
  restart_policy: 'unless-stopped',
  command: '',
  extra_args: '',
  pull_always: false,
  build_args: [],
})

export function DockerConfigFields({ value, onChange, compact = false }: Props) {
  const dc: DockerConfig = { ...defaultDockerConfig(), ...value }
  const mode = dc.deploy_mode || 'dockerfile'

  const update = (patch: Partial<DockerConfig>) => onChange({ ...dc, ...patch })

  const linesToList = (s: string) =>
    s
      .split('\n')
      .map((x) => x.trim())
      .filter(Boolean)

  return (
    <div className="space-y-3 rounded-xl border border-sky-500/30 bg-sky-500/5 p-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 font-medium text-sky-300">
          <Container className="h-4 w-4" />
          Docker 容器部署配置
        </div>
        <div className="flex items-center gap-1">
          {[
            { id: 'dockerfile', label: 'Dockerfile 远端构建' },
            { id: 'image', label: '直接拉取镜像' },
            { id: 'compose', label: 'Docker Compose' },
          ].map((opt) => (
            <button
              key={opt.id}
              type="button"
              onClick={() => update({ deploy_mode: opt.id as DockerConfig['deploy_mode'] })}
              className={`rounded-md border px-2.5 py-1 text-[11px] font-medium transition ${
                mode === opt.id
                  ? 'border-sky-500 bg-sky-500/20 text-sky-200'
                  : 'border-slate-700 bg-slate-900 text-slate-400 hover:text-slate-200'
              }`}
            >
              {opt.label}
            </button>
          ))}
        </div>
      </div>

      {mode === 'compose' ? (
        <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-3">
          <div>
            <label className="ui-label">Compose 文件路径</label>
            <input
              value={dc.compose_file || 'docker-compose.yml'}
              onChange={(e) => update({ compose_file: e.target.value })}
              placeholder="docker-compose.yml"
              className="ui-input font-mono"
            />
          </div>
          <div>
            <label className="ui-label">Compose 项目名 (-p)</label>
            <input
              value={dc.container_name || ''}
              onChange={(e) => update({ container_name: e.target.value })}
              placeholder="留空默认使用服务名"
              className="ui-input font-mono"
            />
          </div>
          <label className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-slate-800 bg-slate-900/70 px-3 text-slate-200">
            <input
              type="checkbox"
              checked={Boolean(dc.pull_always)}
              onChange={(e) => update({ pull_always: e.target.checked })}
              className="accent-sky-500"
            />
            <span className="whitespace-nowrap">每次部署拉取最新镜像</span>
          </label>
        </div>
      ) : (
        <>
          <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-3">
            {mode === 'image' ? (
              <div className="sm:col-span-2">
                <label className="ui-label">Docker 镜像地址 *</label>
                <input
                  value={dc.image || ''}
                  onChange={(e) => update({ image: e.target.value })}
                  placeholder="如：nginx:alpine / redis:7-alpine / ghcr.io/org/app:latest"
                  className="ui-input font-mono"
                />
              </div>
            ) : (
              <>
                <div>
                  <label className="ui-label">Dockerfile 路径</label>
                  <input
                    value={dc.dockerfile || 'Dockerfile'}
                    onChange={(e) => update({ dockerfile: e.target.value })}
                    placeholder="Dockerfile"
                    className="ui-input font-mono"
                  />
                </div>
                <div>
                  <label className="ui-label">镜像名称（可选）</label>
                  <input
                    value={dc.image || ''}
                    onChange={(e) => update({ image: e.target.value })}
                    placeholder="留空自动按容器名打版本标签"
                    className="ui-input font-mono"
                  />
                </div>
              </>
            )}
            <div>
              <label className="ui-label">容器名称 (--name)</label>
              <input
                value={dc.container_name || ''}
                onChange={(e) => update({ container_name: e.target.value })}
                placeholder="留空默认使用服务名"
                className="ui-input font-mono"
              />
            </div>
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="ui-label">端口映射 (-p，每行一条，如 127.0.0.1:8080:8080)</label>
              <textarea
                rows={compact ? 2 : 3}
                value={(dc.ports || []).join('\n')}
                onChange={(e) => update({ ports: linesToList(e.target.value) })}
                placeholder={'127.0.0.1:8080:8080\n127.0.0.1:9090:9090'}
                className="ui-textarea font-mono text-[11px]"
              />
            </div>
            <div>
              <label className="ui-label">数据卷挂载 (-v，每行一条，./ 相对路径自动落盘到 shared/)</label>
              <textarea
                rows={compact ? 2 : 3}
                value={(dc.volumes || []).join('\n')}
                onChange={(e) => update({ volumes: linesToList(e.target.value) })}
                placeholder={'./data:/app/data\n/etc/localtime:/etc/localtime:ro'}
                className="ui-textarea font-mono text-[11px]"
              />
            </div>
          </div>

          <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-3">
            <div>
              <label className="ui-label">重启策略 (--restart)</label>
              <select
                value={dc.restart_policy || 'unless-stopped'}
                onChange={(e) => update({ restart_policy: e.target.value })}
                className="ui-select"
              >
                <option value="unless-stopped">unless-stopped（推荐）</option>
                <option value="always">always（总是重启）</option>
                <option value="on-failure">on-failure（失败时重启）</option>
                <option value="no">no（不自动重启）</option>
              </select>
            </div>
            <div>
              <label className="ui-label">容器网络 (--network，可选)</label>
              <input
                value={dc.network || ''}
                onChange={(e) => update({ network: e.target.value })}
                placeholder="留空默认 bridge，可填 host 或自定义网络"
                className="ui-input font-mono"
              />
            </div>
            <label className="flex h-9 cursor-pointer items-center gap-2 rounded-lg border border-slate-800 bg-slate-900/70 px-3 text-slate-200">
              <input
                type="checkbox"
                checked={Boolean(dc.pull_always)}
                onChange={(e) => update({ pull_always: e.target.checked })}
                className="accent-sky-500"
              />
              <span className="whitespace-nowrap">{mode === 'image' ? '启动前 docker pull' : '构建时 --pull 基础镜像'}</span>
            </label>
          </div>

          {!compact && (
            <div className="grid grid-cols-1 items-end gap-3 sm:grid-cols-2">
              <div>
                <label className="ui-label">覆盖容器启动命令（可选）</label>
                <input
                  value={dc.command || ''}
                  onChange={(e) => update({ command: e.target.value })}
                  placeholder="留空使用镜像默认 CMD"
                  className="ui-input font-mono"
                />
              </div>
              <div>
                <label className="ui-label">额外 docker run 参数（可选）</label>
                <input
                  value={dc.extra_args || ''}
                  onChange={(e) => update({ extra_args: e.target.value })}
                  placeholder="如：--memory 512m --cpus 1"
                  className="ui-input font-mono"
                />
              </div>
            </div>
          )}
        </>
      )}

      <div className="text-[11px] text-sky-300/80">
        提示：服务默认环境变量与本实例环境变量会自动合并写入 <code className="text-sky-200">shared/.env</code>，并通过{' '}
        <code className="text-sky-200">{mode === 'compose' ? '.env' : '--env-file'}</code> 注入容器。
      </div>
    </div>
  )
}
