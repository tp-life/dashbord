/** 详情的资料、设置、版本与本机服务区域。仅展示当前项目或授权插槽的数据，打开区域不执行命令。 */
import { lazy, Suspense, type ReactNode } from 'react'
import { Archive, ArchiveRestore, Download, ExternalLink, FolderOpen, Pencil, Pin, Tag, Trash2 } from 'lucide-react'
import { Card, Notice } from './runtime'
import { relTime, shortSha, type GitStatus, type HubProject } from './api'
import { ProjectStageControl } from './ProjectStageControl'
import { RemoteBinding } from './RemoteBinding'
import type { ProjectLocalRuntime, ProjectRunStats } from './contract'

import { DetailBoundary } from './DeferredSection'

export { DetailBoundary }

/** 接收 renderPanel（宿主插槽回调），返回面板节点。将回调放在错误边界下执行，渲染异常由当前区域捕获。 */
export function DetailExtension({ renderPanel }: { renderPanel: () => ReactNode }) {
  return <div data-project-key-scope="external" className="contents">{renderPanel()}</div>
}

// 资料正文只在用户查看资料时加载。笔记目录和仓库文档可以分别等待，避免阻塞项目计划和导航。
const ProjectReport = lazy(() => import('./ProjectReport').then(module => ({ default: module.ProjectReport })))
const ProjectActivity = lazy(() => import('./ProjectActivity').then(module => ({ default: module.ProjectActivity })))
const ReadmeCard = lazy(() => import('./ReadmeCard').then(module => ({ default: module.ReadmeCard })))
const ProjectNoteCard = lazy(() => import('./ProjectNoteCard').then(module => ({ default: module.ProjectNoteCard })))

/** 接收 value（来自用户或旧同步记录的网址），返回可打开的网页地址。无效协议或包含凭据的链接不渲染为操作。 */
function externalAddress(value: string): string | undefined {
  try {
    const url = new URL(value)
    if (url.username || url.password || !['https:', 'http:'].includes(url.protocol)) return
    return url.href
  } catch {
    return
  }
}

/** 接收项目快照、更新回调、编辑回调与刷新序号，返回资料面板。无仓库时仍可独立维护链接和关联笔记。 */
export function ProjectResources({ project, onChanged, edit, seq, stats }: {
  stats?: ProjectRunStats
  project: HubProject
  onChanged: (project: HubProject) => void
  edit: () => void
  seq: number
}) {
  return (
    <div className="space-y-4">
      <DetailBoundary message="项目检索暂不可用">
        <Suspense fallback={null}>
          <ProjectActivity key={project.id} project={project.id} />
        </Suspense>
      </DetailBoundary>
      <DetailBoundary message="项目复盘暂不可用">
        <Suspense fallback={null}>
          <ProjectReport key={project.id} project={project.id} stats={stats} />
        </Suspense>
      </DetailBoundary>
      <Card title="常用链接" actions={<button type="button" className="ui-btn ui-btn-sm" onClick={edit}>编辑链接</button>}>
        {!project.links?.length && <p className="text-[13px] text-muted">可添加设计稿、文档或测试环境的地址。</p>}
        <div className="flex flex-wrap gap-2">
          {project.links?.map((link, index) => {
            const address = externalAddress(link.url)
            if (!address) return <span key={index} className="text-[13px] text-muted">{link.label} · 地址需修改</span>
            return (
              <a key={index} href={address} target="_blank" rel="noreferrer" title={address}
                className="ui-btn max-w-full text-tone-info">
                <ExternalLink className="h-3.5 w-3.5 shrink-0" aria-hidden />
                <span className="truncate">{link.label || address}</span>
              </a>
            )
          })}
        </div>
      </Card>
      <DetailBoundary message="关联笔记暂不可用">
        <Suspense fallback={<p role="status">正在加载关联笔记…</p>}>
          <ProjectNoteCard key={project.id} project={project} onChanged={onChanged} />
        </Suspense>
      </DetailBoundary>
      {(project.local_dir || project.repo_remote || project.github_repo) && (
        <DetailBoundary message="仓库文档暂不可用">
          <Suspense fallback={<p role="status">正在加载仓库文档…</p>}>
            <ReadmeCard project={project} refreshKey={seq} />
          </Suspense>
        </DetailBoundary>
      )}
    </div>
  )
}

/** 接收项目设置参数对象，包括项目、路径选择状态与授权后的交互回调，返回设置区。
 * 本机能力缺席时仍可查看路径和维护远端引用。归档和回收沿用原有影响预览，错误交由对应操作提示。
 */
export function ProjectSettings({ project, binding, bind, clone, edit, pin, archive, recycle, reloadProjects, openExisting }: {
  project: HubProject
  binding: boolean
  bind?: () => void
  clone?: () => void
  edit: () => void
  pin: () => void
  archive: () => void
  recycle: () => void
  reloadProjects: () => Promise<void>
  openExisting: (id: string) => void
}) {
  const remote = project.repo_remote || project.github_repo
  return (
    <div className="grid gap-4 lg:grid-cols-2">
      <Card title="项目资料" actions={<button type="button" className="ui-btn ui-btn-sm" onClick={edit}>
        <Pencil className="h-3.5 w-3.5" aria-hidden /> 编辑资料
      </button>}>
        <div className="space-y-3 text-[13px]">
          <p className="break-words font-medium text-ink">{project.name}</p>
          <p className="whitespace-pre-wrap break-words text-muted">{project.description || '可以补充简介、标签、常用链接和默认分支。'}</p>
          <ProjectStageControl key={project.id} project={project} reload={reloadProjects} />
          <button type="button" className="ui-btn" onClick={pin}>
            <Pin className="h-3.5 w-3.5" aria-hidden /> {project.pinned ? '取消置顶' : '置顶项目'}
          </button>
        </div>
      </Card>
      <Card title="仓库与本机路径">
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px]">
          <dt className="text-muted">远端</dt><dd className="break-all">{remote || '未关联'}</dd>
          <dt className="text-muted">默认分支</dt><dd className="break-all">{project.default_branch || '未指定'}</dd>
          <dt className="text-muted">本机路径</dt><dd className="break-all">{project.local_dir || '未绑定'}</dd>
        </dl>
        <p className="my-3 text-[12px] text-muted">
          {bind ? '本机路径只在当前设备生效。更换路径会保留项目中的任务和里程碑。' : '当前环境不允许绑定本机路径或克隆仓库。'}
        </p>
        <div className="flex flex-wrap gap-2">
          {bind && <button type="button" className="ui-btn" disabled={binding} onClick={bind}>
            <FolderOpen className="h-3.5 w-3.5" aria-hidden /> {project.local_dir ? '更换路径' : '绑定已有路径'}
          </button>}
          {clone && <button type="button" className="ui-btn" onClick={clone}>
            <Download className="h-3.5 w-3.5" aria-hidden /> 克隆到本机
          </button>}
        </div>
        {!remote && !project.local_dir && !project.archived && (
          <RemoteBinding project={project} busy={binding} reload={reloadProjects} openExisting={openExisting} />
        )}
      </Card>
      <Card title="归档与回收">
        <p className="mb-3 text-[13px] text-muted">归档会从常用列表移除项目，保留项目内容。操作前可以查看影响范围。</p>
        <div className="flex flex-wrap gap-2">
          <button type="button" className="ui-btn" onClick={archive}>
            {project.archived ? <ArchiveRestore className="h-3.5 w-3.5" /> : <Archive className="h-3.5 w-3.5" />}
            {project.archived ? '取消归档' : '归档项目'}
          </button>
          <button type="button" className="ui-btn text-tone-error" onClick={recycle}>
            <Trash2 className="h-3.5 w-3.5" aria-hidden /> 移入回收站…
          </button>
        </div>
      </Card>
    </div>
  )
}

/** 接收 status（GitStatus）和 preview（可选的无参预览回调），返回发布起点。
 * 未授权或没有可发布提交时仅显示仓库状态及原因，读取失败由发布中心处理。
 */
export function ProjectVersion({ status, preview }: { status: GitStatus; preview?: () => void }) {
  return (
    <Card title="版本发布">
      <div className="space-y-3 text-[13px]">
        <p className="break-words font-medium text-ink">{status.detached ? '分离的 HEAD' : status.branch || '当前分支'}</p>
        {status.head_sha ? (
          <>
            <p className="break-words text-muted">{shortSha(status.head_sha)} · {status.head_msg} {relTime(status.head_at)}</p>
            {preview ? <>
              <p className="text-muted">可仅保存计划，或确认创建标签和推送。未提交的改动不会包含在版本中。</p>
              <button type="button" className="ui-btn ui-btn-primary" onClick={preview}>
                <Tag className="h-3.5 w-3.5" aria-hidden /> 新建版本计划
              </button>
            </> : <Notice tone="info">当前环境只允许查看版本记录，无法创建或续办发布计划。</Notice>}
          </>
        ) : <Notice tone="info">当前仓库还没有可发布的提交。</Notice>}
      </div>
    </Card>
  )
}

/** 接收 runtime（宿主已授权的项目服务插槽），返回运行区。加载中与空列表分别展示，用户点击后才进入配置。 */
export function ProjectServices({ runtime }: { runtime: ProjectLocalRuntime }) {
  return (
    <div className="space-y-4">
      <Card title="本机服务" actions={
        <button type="button" className="ui-btn ui-btn-sm" disabled={!runtime.loaded} onClick={() => runtime.openRun()}>配置本机运行</button>
      }>
        <p className="text-[13px] text-muted">
          {!runtime.loaded ? '正在核对本机服务…' : runtime.services.length ? '已关联 ' + runtime.services.length + ' 个本机服务' : '此项目还没有关联本机服务。'}
        </p>
      </Card>
      <DetailBoundary message="本机服务卡片暂不可用">
        <Suspense fallback={<p role="status">正在加载本机服务…</p>}>
          <div data-project-key-scope="external" className="contents">{runtime.card}</div>
        </Suspense>
      </DetailBoundary>
    </div>
  )
}
