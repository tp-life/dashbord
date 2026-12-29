/** 归档、取消归档和快进拉取共用的预览确认流程。目标与回执仅存在于当前操作期间，不入离线队列。 */
import { useRef, useState } from 'react'
import { useShell } from './runtime'
import { projectsApi, type BatchItemResult, type HubProject } from './api'
import { batchTarget, sameTargets, type BatchAction } from './batchTargets'

const labels = { archive: '归档', unarchive: '取消归档', pull_behind: '快进拉取' }

/**
 * 无参数。返回 busy（boolean）和 run（异步操作入口）。预览与执行失败均保留选择并提示原因。
 * 确认窗口由宿主管理，取消时只释放当前操作占用，不向服务端发送写请求。
 */
export function useProjectBatch() {
  const { confirm, notify } = useShell()
  const pending = useRef(false)
  const [busy, setBusy] = useState(false)

  /** 无参数，清除防重复提交标记，无返回值，不抛异常。 */
  function finish() {
    pending.current = false
    setBusy(false)
  }

  /**
   * action（BatchAction）指定操作，projects（HubProject[]）是发起时的目标，
   * done（回执回调）仅在服务端响应后调用。返回 Promise<void>，网络错误提示后结束。
   */
  async function run(action: BatchAction, projects: HubProject[], done: (items: BatchItemResult[]) => void | Promise<void>) {
    if (pending.current || !projects.length) return
    pending.current = true
    setBusy(true)
    const targets = projects.map((p) => batchTarget(action, p))
    const label = labels[action]
    try {
      const { results } = await projectsApi.batch(action, targets, true)
      if (!sameTargets(targets, results) || results.some((item) => !item.ok)) throw new Error('预览范围与所选项目不一致，请刷新后重新选择')
      confirm({
        title: label + ' ' + targets.length + ' 个项目？',
        description: action === 'pull_behind'
          ? '仅对下列仓库执行 git pull --ff-only。分支变化或工作区有改动时将跳过。'
          : action === 'archive'
            ? '归档后可在「已归档」恢复。任务和里程碑会保留，仓库、部署实例和运行中的服务不受影响。'
            : '项目将回到常用列表，并恢复常规仓库扫描。',
        impactTitle: '本次操作范围',
        impactItems: results.map((item, i) => action === 'pull_behind'
          ? item.name + ' · ' + targets[i].branch + ' ← ' + targets[i].upstream + ' · 落后 ' + targets[i].behind + ' 个提交'
          : item.name + ' · ' + item.tasks + ' 个任务 · ' + item.milestones + ' 个里程碑'),
        confirmLabel: label,
        onCancel: finish,
        /** 无参数。返回 Promise<void>，使用原预览版本提交，失败时不自动重试可能已执行的操作。 */
        onConfirm: async () => {
          try {
            const { results: items } = await projectsApi.batch(action, targets, false)
            if (!sameTargets(targets, items)) throw new Error('操作回执与所选项目不一致，请刷新后核对')
            const failed = items.filter((item) => !item.ok)
            const reasons = failed.map((item) => item.name + '（' + item.error + '）').join('、')
            notify(label + '成功 ' + (items.length - failed.length) + ' 个' + (failed.length ? '，未完成 ' + reasons : ''), failed.length > 0)
            await done(items)
          } catch (error) {
            notify(error instanceof Error ? error.message : '操作未确认，请刷新后核对', true)
          } finally {
            finish()
          }
        },
      })
    } catch (error) {
      finish()
      notify(error instanceof Error ? error.message : '无法预览操作范围', true)
    }
  }
  return { run, busy }
}
