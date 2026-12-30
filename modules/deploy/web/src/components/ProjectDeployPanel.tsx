/** 项目部署插槽承载配置、运行证据和实例定位。所有运行数据来自部署自身的概览。 */
import type { InspectionView } from '../inspection'
import { useEffect, useRef, useState } from 'react'
import { Download, Edit2, KeyRound, Rocket } from 'lucide-react'
import type { ConfirmState } from '../runtime'
import type { CloudflareConfig, Deployment, Host, Project } from '../runtime'
import { Card, Notice, Tag } from '../runtime'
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
  updated_at?: string
}

export interface ProjectDeployPanelExtras {
  isRemoteRef?: boolean
  canCloneRemote?: boolean
  onCloneForDeploy?: () => void
  autoSetupSeq?: number
}

export interface ProjectDeployPanelProps extends ProjectDeployPanelExtras {
  project: ProjectBasics
  /** The deploy configuration, undefined while the project is code-only. */
  deployProject?: Project
  projects: Project[]
  deployments: Deployment[]
  inspections: ReadonlyMap<string, InspectionView>
  hosts: Host[]
  cfConfig?: CloudflareConfig | null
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
/** 接收 props（项目及部署能力），返回独立项目面板。未启用部署时降级到引导，不发起巡检。 */
export function ProjectDeployPanel(props: ProjectDeployPanelProps) {
  const { project, deployProject: dp, onNotify } = props
  const [editing, setEditing] = useState<'enable' | 'edit' | null>(null)
  const [pendingAutoCreateLocal, setPendingAutoCreateLocal] = useState(false)
  const [autoCreateLocalSeq, setAutoCreateLocalSeq] = useState(0)
  const lastHandledSetupSeq = useRef(props.autoSetupSeq || 0)

  useEffect(() => {
    const seq = props.autoSetupSeq || 0
    if (seq <= lastHandledSetupSeq.current) return
    lastHandledSetupSeq.current = seq
    if (!dp) {
      setPendingAutoCreateLocal(true)
      setEditing('enable')
    } else {
      setAutoCreateLocalSeq((n) => n + 1)
    }
  }, [props.autoSetupSeq, dp])

  const editor = editing && (
    <ServiceEditorModal
      mode={editing}
      project={editing === 'edit' ? dp : project}
      onClose={() => {
        setPendingAutoCreateLocal(false)
        setEditing(null)
      }}
      onSaved={() => {
        const shouldOpenLocalCreate = pendingAutoCreateLocal
        setPendingAutoCreateLocal(false)
        setEditing(null)
        props.onRefresh()
        props.onProjectChanged()
        if (shouldOpenLocalCreate) {
          setAutoCreateLocalSeq((n) => n + 1)
        }
      }}
      onNotify={onNotify}
    />
  )

  if (!dp) {
    const needsCloneFirst = (props.isRemoteRef || (!project.local_dir && props.canCloneRemote)) && Boolean(props.onCloneForDeploy)
    return (
      <Card title="部署">
        <div className="space-y-3 text-[13px] text-muted">
          {needsCloneFirst ? (
            <>
              <p>
                该项目当前仅保存了远程仓库引用，尚未克隆到本机。点击下方按钮选择本地存放目录完成自动克隆后，即可自动识别项目结构并部署到<strong>本机</strong>或远程服务器。
              </p>
              <div className="flex flex-wrap items-center gap-2">
                <button type="button" className="ui-btn ui-btn-primary" onClick={props.onCloneForDeploy}>
                  <Download className="h-3.5 w-3.5" /> 选择目录克隆并配置部署
                </button>
                <button type="button" className="ui-btn" onClick={() => setEditing('enable')}>
                  <Rocket className="h-3.5 w-3.5" /> 不克隆直接配置（如 Docker 镜像）
                </button>
              </div>
            </>
          ) : (
            <>
              <p>这个项目还没有部署配置。配置后可以直接部署到<strong>本机</strong>（免 SSH / 免 sudo 托管进程、Docker、系统服务或静态站点），也可以发布到一台或多台远程机器。</p>
              <p>会根据项目目录自动识别类型、构建命令与产物映射，保存前可以修改。</p>
              <button type="button" className="ui-btn ui-btn-primary" onClick={() => setEditing('enable')}>
                <Rocket className="h-3.5 w-3.5" /> 配置部署
              </button>
            </>
          )}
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
            <div className="flex flex-wrap items-center gap-1.5">
              {props.canCloneRemote && props.onCloneForDeploy && (
                <button type="button" className="ui-btn ui-btn-primary h-7 px-2.5 text-[12px]" onClick={props.onCloneForDeploy}>
                  <Download className="h-3 w-3" /> 选择目录克隆到本地
                </button>
              )}
              <button type="button" className="ui-btn h-7 px-2.5 text-[12px]" onClick={() => setEditing('edit')}>
                配置本机路径
              </button>
            </div>
          }
        >
          当前设备尚未设置本机源码路径（多端同步不会同步 local_dir），请先选择目录克隆到本地或绑定已有目录后再执行发版。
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
          <dt className="text-muted">默认部署目录</dt>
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
                  : dp.build_command || '不构建，直接同步本地文件/目录'}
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
        inspections={props.inspections}
        deployments={props.deployments}
        projects={props.projects}
        hosts={props.hosts}
        cfConfig={props.cfConfig}
        onRefresh={props.onRefresh}
        onOpenDeploy={props.onOpenDeploy}
        onOpenBatchDeploy={props.onOpenBatchDeploy}
        focusId={props.focusDeploymentId}
        focusSeq={props.focusSeq}
        autoCreateLocalSeq={autoCreateLocalSeq}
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
        <Card title="产物库" description="本机构建或收集的版本化产物，可以选历史稳定版发到本机或任意远程实例">
          <ArtifactLibrary project={dp} onNotify={onNotify} onRequestConfirm={props.onRequestConfirm} />
        </Card>
      ) : null}
      {editor}
    </div>
  )
}
