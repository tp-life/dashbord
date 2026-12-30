/** 设置页中的阶段变更只提交当前项目版本和单个命令，不修改归档、任务、仓库或运行状态。 */
import { useRef, useState } from 'react'
import type { HubProject } from './api'
import { api } from './runtime'
import { activeStages, stageLabel } from './projectList'

/** 接收项目 project 和重读列表的回调 reload，返回阶段控件。请求失败保留原阶段供核对，不自动重发。 */
export function ProjectStageControl({ project, reload }: { project: HubProject; reload: () => Promise<void> }) {
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const sending = useRef(false)
  const paused = project.stage?.startsWith('paused:')
  const original = paused ? project.stage?.slice(7) : project.stage

  /** 接收 action（阶段或暂停、恢复指令），返回 Promise<void>。请求使用用户看到的项目版本，冲突后必须重新选择。 */
  async function submit(action: string) {
    if (!action || sending.current || project.archived) return
    sending.current = true
    setPending(true)
    setError('')
    try {
      await api('/api/projects-hub/' + encodeURIComponent(project.id) + '/stage', {
        method: 'POST', body: JSON.stringify({ action, expected_updated_at: project.updated_at }),
      })
      await reload()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : '阶段变更未确认，请刷新核对。')
    } finally {
      sending.current = false
      setPending(false)
    }
  }

  return <div className="space-y-1.5">
    <div className="flex flex-wrap items-center gap-2">
      <span>项目阶段</span>
      {project.archived ? <span>已归档 · 归档前{stageLabel(project.stage)}</span> : paused ? <>
        <span>已暂停</span>
        <button type="button" className="ui-btn ui-btn-sm" disabled={pending}
          onClick={() => void submit('resume')}>恢复到{stageLabel(original)}</button>
      </> : <>
        <select aria-label="项目阶段" className="ui-select h-8 w-auto" disabled={pending} value={project.stage || ''}
          onChange={event => void submit(event.target.value)}>
          <option disabled value="">未设置</option>
          {Object.entries(activeStages).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
        </select>
        {project.stage && <button type="button" className="ui-btn ui-btn-sm" disabled={pending}
          onClick={() => void submit('pause')}>暂停项目</button>}
      </>}
    </div>
    <p className="text-xs text-muted">{project.archived ? '取消归档后可调整阶段。' : '暂停会保留当前阶段，服务和任务不受影响。'}</p>
    {error && <p role="alert" className="text-xs text-tone-error">{error}
      <button className="ui-btn ui-btn-sm" type="button" disabled={pending} onClick={() => void reload()}>刷新项目</button>
    </p>}
  </div>
}
