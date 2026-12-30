/** 看板只接受来自当前任务、当前编号和所选完整提交的交付结果。仓库摘要仅在本次弹窗内回传。 */
import type { Task } from './api'
import type { BoardColumn } from './boardColumns'

/** 服务端按本机工作树和目标分支核对的临时预览。生成时不改变任务状态。 */
export type DeliveryPreview = {
  task_id: string; number: number; project_id: string; task_version: string; project_version: string
  workspace_version: string; sha: string; head: string
  choice: { intent: 'fixes' | 'closes'; branch: string }; column: BoardColumn
}

/** 接收 task（Task，看板快照）、sha（string，选中的完整提交）与 proof（DeliveryPreview，核验回执）。
 * 无返回值。身份、版本、目标或已保存的验收结果不符时抛错，禁止在原勾选上切换动作。 */
export function verifyDeliveryPreview(task: Task, sha: string, proof: DeliveryPreview) {
  const intent = proof?.choice?.intent
  if (proof?.sha !== sha || proof.task_id !== task.id || proof.number !== task.number ||
    proof.project_id !== task.project_id || proof.task_version !== task.updated_at || !proof.project_version ||
    !/^[0-9a-f]{64}$/.test(proof.workspace_version) || !/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(proof.head) ||
    !proof.choice?.branch || !proof.column?.id || !proof.column.name ||
    !(intent === 'fixes' && proof.column.semantic === 'verify' ||
      intent === 'closes' && proof.column.semantic === 'done' && task.work?.acceptance?.trim())) {
    throw new Error('交付依据已变化，请刷新任务')
  }
}

/** 接收 proof（DeliveryPreview，已批准的预览）和 saved（Task，写入后回读的任务）。
 * 无返回值。并发重开、返回其他仓库的同号任务或只有普通提交关联时抛错，要求重读，禁止自动重试。 */
export function verifyDeliveryReceipt(proof: DeliveryPreview, saved: Task) {
  const receipt = saved?.work?.deliveries?.[proof.sha]
  const closing = proof.choice.intent === 'closes'
  if (saved?.id !== proof.task_id || saved.project_id !== proof.project_id || saved.number !== proof.number ||
    saved.column_id !== proof.column.id || receipt?.intent !== proof.choice.intent || receipt.branch !== proof.choice.branch ||
    (closing ? saved.status !== 'done' || saved.closed_by_commit !== proof.sha : saved.status !== 'doing' || !!saved.closed_by_commit)) {
    throw new Error('未收到相符的交付回执')
  }
}
