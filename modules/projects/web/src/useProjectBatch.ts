/** 归档、取消归档和快进拉取共用的预览确认流程。目标与回执仅存在于当前操作期间，不入离线队列。 */
import { canApprove, runPullQueue, type PullProgress, type PullReview } from './pullQueue'
import { useEffect, useRef, useState } from 'react'
import { CAP, useCapability, useShell } from './runtime'
import { projectsApi, type BatchItemResult, type ProjectSummary } from './api'
import { batchCounts, batchLabels, batchOutcome, batchTarget, sameTargets, previewStillCurrent, type BatchAction, type BatchReport } from './batchTargets'

/**
 * 无参数。返回占用状态、操作入口、快进预览及进度、停止排队方法和本页回执。预览与执行错误在页面提示。
 * 归档仍由宿主弹窗整体确认，快进在项目面板逐仓选择。页面切换不能撤销已发出的请求。
 */
export function useProjectBatch() {
  const { confirm, notify } = useShell()
  const canPull = useCapability(CAP.projectScripts).available
  const pending = useRef(false)
  const [review, setReview] = useState<PullReview>()
  const [progress, setProgress] = useState<PullProgress>()
  const queue = useRef<AbortController | null>(null)
  // 离开页面后停止新的派发，保留已经发出的写请求，不把断开页面当作服务端回滚。
  useEffect(() => () => queue.current?.abort(), [])

  /** 无参数、无返回值。只通知调度器停止出队，不取消任何在途的 HTTP 写入。 */
  function stopQueue() {
    queue.current?.abort()
  }
  const [busy, setBusy] = useState(false)
  const [report, setReport] = useState<BatchReport>()

  /** 无参数和返回值。只移除当前界面的操作结果，无持久化副作用。 */
  function dismiss() {
    setReport(undefined)
  }

  /** 无参数，清除防重复提交标记，无返回值，不抛异常。 */
  function finish() {
    pending.current = false
    setBusy(false)
  }

  /**
   * action（BatchAction）指定操作，projects（ProjectSummary[]）是发起时的目标，
   * done（回执回调）仅在服务端响应后调用。current（最新目标读取函数）在确认前核对实际可见范围，scope（可选文本）说明筛选排除情况。
   * 返回 Promise<void>，网络错误提示后结束。
   */
  async function run(action: BatchAction, projects: ProjectSummary[], done: (items: BatchItemResult[]) => void | Promise<void>,
    current: () => ProjectSummary[], scope?: string) {
    if (pending.current || !projects.length || (action === 'pull_behind' && !canPull)) return
    pending.current = true
    setBusy(true)
    const targets = projects.map((p) => batchTarget(action, p))
    const label = batchLabels[action]
    /** 无参数、无返回值。离开列表或预览期间范围变化时抛错，避免确认旧弹窗误操作已隐藏目标。 */
    function ensureCurrent() {
      if (!previewStillCurrent(action, targets, current())) throw new Error('列表范围或项目状态已变化，请重新预览')
    }
    try {
      const { results } = await projectsApi.batch(action, targets, true)
      if (!sameTargets(targets, results)) throw new Error('预览范围与所选项目不一致，请刷新后重新选择')
      ensureCurrent()
      if (action === 'pull_behind') {
        const items = targets.map((target, i) => ({ target, preview: results[i] }))
        let settled = false

        /** 无参数，无返回值。关闭未执行预览时保留上次有效回执，失效的二次点击不再启动操作。 */
        function close() {
          if (settled) return
          settled = true
          setReview(undefined)
          finish()
        }

        /** 以 ids（逐项确认的项目集合）启动队列，返回回执处理完成通知。选择或项目范围漂移时拒绝，单仓错误不清空其他结果。 */
        async function approve(ids: Set<string>) {
          if (settled) return
          settled = true
          setReview(undefined)
          const ctl = new AbortController()
          queue.current = ctl
          try {
            ensureCurrent()
            const chosen = items.filter(item => ids.has(item.target.id) && canApprove(item))
            if (!chosen.length || chosen.length !== ids.size) throw new Error('请选择已通过检查的仓库')
            setReport(undefined)
            // 队列不传递取消信号到写请求。每次只提交一个目标，仓库锁内仍需再次核实工作树和上游。
            const receipts = await runPullQueue(chosen, ctl.signal, async item => {
              const reply = await projectsApi.batch('pull_behind', [{ ...item.target, pull_proof: item.preview.pull!.proof }], false)
              if (!sameTargets([item.target], reply.results)) throw new Error('项目回执不匹配')
              return reply.results[0]
            }, setProgress)
            const entries = receipts.map((item, i) => ({
              target: chosen[i].target, name: item.name, outcome: batchOutcome(item), reason: item.error,
            }))
            setReport({ action: 'pull_behind', entries })
            const { counts, summary } = batchCounts(entries)
            notify('快进拉取 · ' + summary, counts.success !== entries.length)
            try { await done(receipts) } catch { notify('回执已保留，请手动刷新项目列表', true) }
          } catch (error) {
            notify(error instanceof Error ? error.message : '无法提交批量操作', true)
          } finally {
            queue.current = null
            setProgress(undefined)
            finish()
          }
        }
        setReview({ items, scope, approve, close })
        return
      }
      if (results.some(item => !item.ok || !Number.isSafeInteger(item.tasks) || !Number.isSafeInteger(item.milestones) ||
        item.tasks < 0 || item.milestones < 0)) throw new Error('归档预览不完整，请刷新')
      // 预览中的数量与项目时间戳共同参与提交。确认期间独立编辑任务或里程碑也会使数量过期。
      const confirmed = targets.map((target, i) => ({
        ...target, expected_tasks: results[i].tasks, expected_milestones: results[i].milestones,
      }))
      let settled = false
      confirm({
        title: label + ' ' + targets.length + ' 个项目？',
        description: action === 'archive'
          ? '归档后可在「已归档」恢复。任务和里程碑会保留，仓库、部署实例和运行中的服务不受影响。'
          : '项目将回到常用列表，并恢复常规仓库扫描。',
        impactTitle: scope || '本次操作范围',
        impactItems: results.map(item => item.name + ' · ' + item.tasks + ' 个任务 · ' + item.milestones + ' 个里程碑'),
        confirmLabel: label,
        /** 无参数，无返回值。取消后的迟到确认回调不能复用旧的项目范围。 */
        onCancel: () => {
          if (settled) return
          settled = true
          finish()
        },
        /** 无参数。返回 Promise<void>，使用原预览版本提交，失败时不自动重试可能已执行的操作。 */
        onConfirm: async () => {
          if (settled) return
          settled = true
          let awaitingReceipt = false
          try {
            ensureCurrent()
            // 送出写请求前废弃上一轮回执。即使本次中途断网，旧回执也不能成为重复执行的入口。
            setReport(undefined)
            awaitingReceipt = true
            const { results: items } = await projectsApi.batch(action, confirmed, false)
            if (!sameTargets(targets, items)) throw new Error('操作回执与所选项目不一致，请刷新后核对')
            const entries = items.map((item, i) => ({
              target: targets[i], name: item.name, outcome: batchOutcome(item), reason: item.error,
            }))
            const { counts, summary } = batchCounts(entries)
            awaitingReceipt = false
            setReport({ action, entries })
            notify(label + ' · ' + summary + (entries.length === 1 && entries[0].reason ? ' · ' + entries[0].reason : ''),
              counts.success !== entries.length)
            // 服务端已确认的结果独立于目录加载，刷新失败时仍须保留原回执。
            try {
              await done(items)
            } catch {
              notify('已收到操作回执，项目列表刷新失败，请手动刷新', true)
            }
          } catch (error) {
            const status = (error as { status?: number })?.status
            // 预检冲突和权限拒绝不会启动操作。网络中断或回执乱序时则无法判断哪些目标已经执行。
            if (awaitingReceipt && ![400, 401, 403, 409].includes(status ?? 0)) {
              const reason = '未收到完整回执，请刷新并逐项核对，避免重复执行'
              setReport({ action, entries: targets.map((target, i) => ({
                target, name: projects[i].name, outcome: 'unconfirmed', reason,
              })) })
              notify(reason, true)
            } else {
              notify(error instanceof Error ? error.message : '请刷新后重新预览', true)
            }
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
  return { run, busy, report, dismiss, review, progress, stopQueue, canPull }
}
