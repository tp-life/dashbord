/** 继续工作只恢复项目页签或计划编辑器。运行、切换分支、打开本机目录都需要另行选择，不能从历史重放。 */
import { useEffect, useState } from 'react'
import { ArrowRight, CheckSquare, Flag, GitBranch, History, RefreshCw } from 'lucide-react'
import { useHiddenFeatures } from './ProjectDisplaySettings'
import { isRemoteRef, planApi, relTime, type ProjectSummary, type ResumeSummary } from './api'
import { availableTabs, TABS, type Visit } from './projectVisits'
import { Card } from './runtime'

/** 接收 p（当前项目列表快照），返回本机分支与改动提示。缓存不可用时不推断仓库干净，不读取本机文件。 */
function repositoryHint(p: ProjectSummary): string {
  if (isRemoteRef(p)) return '仅远端 · 可在项目中绑定目录或克隆'
  if (!p.local_dir) return '未绑定本机目录 · 可继续计划'
  const git = p.git
  if (!git) return '本机目录尚未检查'
  if (git.error) return '本机目录需要核对'
  if (!git.is_repo) return '本机目录 · 非 Git 仓库'
  const changes = git.changed + git.untracked + (git.conflicted || 0)
  const branch = git.detached ? '分离的 HEAD' : git.branch || '分支未知'
  return branch + ' · ' + (changes ? changes + ' 项改动' : '没有未提交改动')
}

/** 接收 stats（本次授权得到的服务计数），返回纯展示文本。未授权或采样过期时保留未知状态，无异常。 */
function runtimeHint(stats: ResumeSummary['services']): string {
  if (!stats) return '本机服务未核实'
  if (!stats.total) return '未关联本机服务'
  const items = ['本机服务 ' + stats.running + '/' + stats.total + ' 运行中']
  if (stats.unknown) items.push(stats.unknown + ' 个状态未知')
  if (stats.building) items.push(stats.building + ' 个重建中')
  return items.join(' · ')
}

/**
 * 接收 project（未归档项目）、visit（实际访问位置）、canDeploy、canUseServices（当前可选模块能力）及 onOpen（只读导航回调）。
 * 返回上次位置和可用的返回操作。摘要请求独立于任务概览，未知服务和已移除的任务都不会阻塞项目导航。
 */
export function ResumeCard({ project, visit, canDeploy, canUseServices, onOpen }: {
  project: ProjectSummary
  visit: Visit
  canDeploy: boolean
  canUseServices: boolean
  onOpen: (id: string, ref?: string) => void
}) {
  const hidden = useHiddenFeatures()
  const [result, setResult] = useState<ResumeSummary | null>(null)
  const [failure, setFailure] = useState('')
  const [blocked, setBlocked] = useState(false)
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    // 父页的项目快照在同步通知与重连后替换。撤销旧请求，防止切换项目后把迟到的标题写入新卡片。
    const request = new AbortController()
    setFailure('')
    setResult(null)
    setBlocked(false)
    planApi.resume(project.id, visit.ref, request.signal).then(
      /** 接收 data（定位响应），无返回值。丢弃其他请求的结果，不能从响应扩展原来的导航范围。 */
      data => {
        if (request.signal.aborted) return
        if (data.project_id !== project.id || (data.ref && data.ref !== visit.ref)) {
          setFailure('位置已变化，请重新核对。')
          return
        }
        setResult(data)
      },
      /** 接收 error（请求错误），无返回值。失去访问权或项目消失后不能继续使用旧快照。 */
      (error: unknown) => {
        if (request.signal.aborted) return
        const status = (error as { status?: number })?.status
        if (status === 401 || status === 403 || status === 404) {
          setBlocked(true)
          setFailure(status === 404 ? '上次的位置已不可用，请刷新项目列表。' : '暂时没有权限访问上次的位置。')
          return
        }
        setFailure('暂时无法核对上次的计划项和运行状态。')
      },
    )
    return () => request.abort()
  }, [project, visit.ref, attempt])

  if (blocked) return <p role="status" className="text-[13px] text-muted">{failure}</p>

  // 不将其他设备上的分支、编辑器或部署动作带回本机。页签已不可用时明确回到计划。
  // 概览只看快照，不启动 Git。未知仓库允许进入详情等待路径核实，已知失效时明确引导返回计划。
  const local = !!project.local_dir && !project.git?.error
  const tabs = availableTabs({ git: local && (project.git?.is_repo ?? true),
    platform: !!(project.repo_remote || project.github_repo), deploy: canDeploy, services: local && canUseServices })
  const unavailable = hidden.has(visit.tab) || !tabs.includes(visit.tab)
  const tab = unavailable ? 'plan' : visit.tab
  const label = TABS.find(item => item.value === tab)?.label
  const milestone = result?.ref?.startsWith('milestone:')
  const ItemIcon = milestone ? Flag : CheckSquare
  const checked = project.git?.checked_at

  return (
    <Card title="上次查看" flush>
      <div className="flex flex-wrap items-center gap-3 px-4 py-3">
        <div className="min-w-0 flex-1 basis-64 space-y-1.5">
          <div className="flex items-center gap-2">
            <History className="h-4 w-4 shrink-0 text-muted" aria-hidden />
            <span className="truncate text-[14px] font-semibold text-ink">{project.name}</span>
            <time className="shrink-0 text-[12px] text-muted" dateTime={new Date(visit.at).toISOString()}>
              {relTime(new Date(visit.at).toISOString())}
            </time>
          </div>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[12px] text-muted">
            <span className="inline-flex min-w-0 items-center gap-1">
              <GitBranch className="h-3.5 w-3.5 shrink-0" aria-hidden />
              <span className="truncate">{repositoryHint(project)}</span>
            </span>
            {checked && <span>检查于{relTime(checked)}</span>}
            {result && !hidden.has('services') && <span>{runtimeHint(result.services)}</span>}
          </div>
          {unavailable && <p className="text-[12px] text-muted">上次的页签已隐藏或暂不可用，可以先打开计划。</p>}
        </div>
        <button type="button" className="ui-btn ui-btn-primary" onClick={() => onOpen(project.id, 'tab:' + tab)}>
          返回{label} <ArrowRight className="h-3.5 w-3.5" aria-hidden />
        </button>
      </div>
      {result?.ref && (
        <button type="button" onClick={() => onOpen(project.id, result.ref)}
          className="flex w-full items-center gap-2 border-t border-hairline-soft px-4 py-3 text-left text-[13px] hover:bg-surface">
          <ItemIcon className="h-4 w-4 shrink-0 text-muted" aria-hidden />
          <span className="shrink-0 text-muted">{milestone ? '里程碑' : '任务 #' + result.number}</span>
          <span className="min-w-0 flex-1 truncate font-medium text-ink">{result.title}</span>
          <span className="shrink-0 text-muted">{result.done ? '已完成' : '继续查看'}</span>
          <ArrowRight className="h-3.5 w-3.5 shrink-0" aria-hidden />
        </button>
      )}
      {visit.ref && result && !result.ref && (
        <p className="px-4 pb-3 text-[12px] text-muted">上次查看的计划项已不可用。</p>
      )}
      {!result && !failure && <p role="status" className="px-4 pb-3 text-[12px] text-muted">正在核对上次的位置…</p>}
      {failure && <div role="status" className="flex flex-wrap items-center gap-2 px-4 pb-3 text-[12px] text-tone-warn">
        {failure}
        <button type="button" className="ui-btn ui-btn-sm" onClick={() => setAttempt(n => n + 1)}>
          <RefreshCw className="h-3 w-3" aria-hidden /> 重试
        </button>
      </div>}
    </Card>
  )
}
