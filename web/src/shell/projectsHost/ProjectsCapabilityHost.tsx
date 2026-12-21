import { lazy, Suspense, useEffect, useState } from 'react'
import { shellBroker } from '../broker'
import { useFeatures } from '../features'
import { openLink } from '../live'
import { planApi, type Milestone, type Task } from '@workbench-modules/projects/api'

const TaskDialog = lazy(() => import('@workbench-modules/projects/PlanDialogs').then((m) => ({ default: m.TaskDialog })))

interface TaskEditorRequest {
  projectId: string
  projectName?: string
  task: Task
  milestones: Milestone[]
  resolve: (res: { saved: boolean }) => void
}

/**
 * Registers the Level-3 cross-module UI capability `projects.open_task_editor.v1` on `shellBroker`.
 * When standalone modules (such as `@workbench-modules/schedule`) edit a project task, Dashbord
 * renders its full native `TaskDialog` (with milestones, priority, reminders, description & delete)
 * instead of a stripped-down fallback dialog.
 */
export function ProjectsCapabilityHost() {
  const { enabled } = useFeatures()
  const [req, setReq] = useState<TaskEditorRequest | null>(null)
  const projectsEnabled = enabled('projects')

  useEffect(() => {
    if (!projectsEnabled) return
    return shellBroker.provide(
      'projects',
      {
        id: 'projects.open_task_editor.v1',
        title: '打开项目任务编辑弹窗',
        description: '由项目模块托管完整任务编辑表单（含里程碑、优先级、截止提醒与关联提交）',
        effect: 'write',
      },
      async (input: { project_id?: string; project_name?: string; task?: Task }) => {
        if (!input?.project_id || !input?.task) {
          return { saved: false }
        }
        let milestones: Milestone[] = []
        try {
          const plan = await planApi.get(input.project_id)
          milestones = plan.milestones || []
        } catch {
          // proceed without milestones list if unavailable
        }
        return new Promise<{ saved: boolean }>((resolve) => {
          setReq({
            projectId: input.project_id!,
            projectName: input.project_name,
            task: input.task!,
            milestones,
            resolve,
          })
        })
      },
    )
  }, [projectsEnabled])

  if (!req) return null

  return (
    <Suspense fallback={null}>
      <TaskDialog
        projectId={req.projectId}
        projectName={req.projectName}
        task={req.task}
        milestones={req.milestones}
        onOpenProject={() => {
          const target = { module: 'projects', tab: req.projectId, ref: `task:${req.task.id}` }
          const done = req.resolve
          setReq(null)
          done({ saved: false })
          openLink(target)
        }}
        onClose={() => {
          const done = req.resolve
          setReq(null)
          done({ saved: false })
        }}
        onSaved={() => {
          const done = req.resolve
          setReq(null)
          done({ saved: true })
        }}
      />
    </Suspense>
  )
}
