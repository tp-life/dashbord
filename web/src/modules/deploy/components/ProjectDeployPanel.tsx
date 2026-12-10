import { useState } from 'react'
import { Edit2, KeyRound, Rocket } from 'lucide-react'
import type { ConfirmState } from '../../../components/ConfirmModal'
import type { Deployment, Host, Project } from '../../../types'
import { Card, Notice, Tag } from '../../../ui/kit'
import { DeploymentsPage } from '../pages/DeploymentsPage'
import { ArtifactLibrary } from './ArtifactLibrary'
import { ServiceEditorModal, ServiceTypeBadge } from './ServiceEditor'

/** The fields of a project the panel needs when it is not a deploy project yet. */
export interface ProjectBasics {
  id: string
  name: string
  slug: string
  description: string
  local_dir: string
}

export interface ProjectDeployPanelProps {
  project: ProjectBasics
  /** The deploy configuration, undefined while the project is code-only. */
  deployProject?: Project
  projects: Project[]
  deployments: Deployment[]
  hosts: Host[]
  /** Deploy data changed (configuration saved). */
  onRefresh: () => void
  /** The project itself changed (kind became deploy). */
  onProjectChanged: () => void
  onOpenDeploy: (d: Deployment, autoStart?: boolean) => void
  onOpenBatchDeploy: (p: Project, instances: Deployment[]) => void
  onOpenProjectEnv: (p: Project) => void
  onOpenEnv: (d: Deployment, p?: Project) => void
  onOpenLogs: (d: Deployment) => void
  onOpenCaddy: (d: Deployment) => void
  onOpenTerminal: (d: Deployment) => void
  onOpenHost: (hostId: string) => void
  onRequestConfirm: (state: ConfirmState) => void
  onNotify: (msg: string, isError?: boolean) => void
  focusDeploymentId?: string
  focusSeq?: number
}

/** 项目 › 部署: configuration, instances on machines and the artifact library of one project. */
export function ProjectDeployPanel(props: ProjectDeployPanelProps) {
  const { project, deployProject: dp, onNotify } = props
  const [editing, setEditing] = useState<'enable' | 'edit' | null>(null)

  const editor = editing && (
    <ServiceEditorModal
      mode={editing}
      project={editing === 'edit' ? dp : project}
      onClose={() => setEditing(null)}
      onSaved={() => {
        setEditing(null)
        props.onRefresh()
        props.onProjectChanged()
      }}
      onNotify={onNotify}
    />
  )

  if (!dp) {
    return (
      <Card title="部署">
        <div className="space-y-3 text-[13px] text-muted">
          <p>这个项目还没有部署配置。配置后可以在本机构建产物，并部署到一台或多台机器（systemd、Docker / Compose、前端静态 + Caddy 或纳管已有服务）。</p>
          <p>会根据项目目录自动识别类型、构建命令与产物映射，保存前可以修改。</p>
          <button type="button" className="ui-btn ui-btn-primary" onClick={() => setEditing('enable')}>
            <Rocket className="h-3.5 w-3.5" /> 配置部署
          </button>
        </div>
        {editor}
      </Card>
    )
  }

  const envCount = dp.default_env_vars?.length || 0
  const docker = dp.service_type === 'docker'
  const isDockerImage = docker && dp.default_docker_config?.deploy_mode === 'image'
  const missingLocalPath = !dp.local_dir && dp.service_type !== 'legacy' && !isDockerImage
  const mappingSummary =
    dp.artifact_mappings?.length > 0
      ? dp.artifact_mappings.map((m) => `${m.source || '.'} → ${m.target || '.'}${m.executable ? ' (+x)' : ''}`).join('，')
      : '全部内容 (. → .)'
  return (
    <div className="space-y-5">
      {missingLocalPath && (
        <Notice
          tone="warn"
          action={
            <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" onClick={() => setEditing('edit')}>
              配置本机路径
            </button>
          }
        >
          当前设备尚未设置本机路径（多端同步不会同步本机路径 local_dir），请配置本机文件或目录后再执行本地部署。
        </Notice>
      )}
      <Card
        title="部署配置"
        actions={
          <>
            <button type="button" className="ui-btn h-8" onClick={() => props.onOpenProjectEnv(dp)}>
              <KeyRound className="h-3.5 w-3.5" /> 环境变量
              {envCount > 0 && <span className="font-mono text-[11px] text-muted">{envCount}</span>}
            </button>
            <button type="button" className="ui-btn h-8" onClick={() => setEditing('edit')}>
              <Edit2 className="h-3.5 w-3.5" /> 编辑配置
            </button>
          </>
        }
      >
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-6 gap-y-2 text-[13px] sm:grid-cols-[auto_minmax(0,1fr)_auto_minmax(0,1fr)]">
          <dt className="text-muted">类型</dt>
          <dd className="flex items-center gap-1.5">
            <ServiceTypeBadge type={dp.service_type} />
            <Tag mono>{dp.slug}</Tag>
          </dd>
          <dt className="text-muted">远端目录</dt>
          <dd className="truncate font-mono text-[12px]">{dp.default_remote_dir || '—'}</dd>
          {dp.service_type !== 'legacy' && (
            <>
              <dt className="text-muted">本机路径</dt>
              <dd className="truncate font-mono text-[12px]" title={dp.local_dir}>
                {dp.local_dir || '—'}
              </dd>
              <dt className="text-muted">{docker ? 'Docker' : '构建命令'}</dt>
              <dd className="truncate font-mono text-[12px]" title={docker ? undefined : dp.build_command}>
                {docker
                  ? `${dp.default_docker_config?.deploy_mode || 'dockerfile'}${dp.default_docker_config?.image ? ` · ${dp.default_docker_config.image}` : ''}`
                  : dp.build_command || '不构建，直接上传本地文件/目录'}
              </dd>
            </>
          )}
          {!docker && dp.service_type !== 'legacy' && (
            <>
              <dt className="text-muted">启动命令</dt>
              <dd className="truncate font-mono text-[12px]" title={dp.default_exec_start}>
                {dp.default_exec_start || '—'}
              </dd>
              <dt className="text-muted">上传映射</dt>
              <dd className="truncate font-mono text-[12px]" title={mappingSummary}>
                {mappingSummary}
              </dd>
            </>
          )}
          {dp.service_type !== 'legacy' && (
            <>
              <dt className="text-muted">忽略不上传</dt>
              <dd className="flex flex-wrap items-center gap-1 sm:col-span-3">
                {dp.ignore_patterns?.length ? (
                  dp.ignore_patterns.map((pat) => (
                    <Tag key={pat} mono>
                      {pat}
                    </Tag>
                  ))
                ) : (
                  <span className="text-[12px] text-muted-soft">未配置（点右上角「编辑配置」可指定忽略目录）</span>
                )}
              </dd>
            </>
          )}
        </dl>
      </Card>

      <DeploymentsPage
        projectId={dp.id}
        deployments={props.deployments}
        projects={props.projects}
        hosts={props.hosts}
        onRefresh={props.onRefresh}
        onOpenDeploy={props.onOpenDeploy}
        onOpenBatchDeploy={props.onOpenBatchDeploy}
        focusId={props.focusDeploymentId}
        focusSeq={props.focusSeq}
        onOpenProject={() => {}}
        onOpenTerminal={props.onOpenTerminal}
        onOpenHost={props.onOpenHost}
        onOpenEnv={props.onOpenEnv}
        onOpenLogs={props.onOpenLogs}
        onOpenCaddy={props.onOpenCaddy}
        onRequestConfirm={props.onRequestConfirm}
        onNotify={onNotify}
      />

      {dp.service_type !== 'docker' || dp.local_dir ? (
        <Card title="产物库" description="本机构建或收集的版本化产物，可以选历史稳定版发到任意实例">
          <ArtifactLibrary project={dp} onNotify={onNotify} onRequestConfirm={props.onRequestConfirm} />
        </Card>
      ) : null}
      {editor}
    </div>
  )
}
