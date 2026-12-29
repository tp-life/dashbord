/** 捕获入口共享服务。操作身份只在客户端首次提交时分配，离线记录和联机请求使用同一份载荷。 */
import { capturesApi, notesApi, type CaptureInput, type CaptureItem, type OrganizeInput } from './api'
import { enqueueOfflineOp, offlineID } from './offlineStore'
import { isLikelyNetworkError } from './draftStore'

/** 接收捕获参数和可选采集时刻，返回固定日期与标识的副本。随机源不可用时抛错，禁止无身份提交。 */
export function prepareCapture(input: CaptureInput, now = new Date()) {
  const date = [now.getFullYear(), now.getMonth() + 1, now.getDate()].map((n) => String(n).padStart(2, '0')).join('-')
  return { ...input, capture_id: input.capture_id || offlineID(), captured_date: input.captured_date || date }
}

/** 发送已分配身份的请求。返回服务端条目或空值表示已在本机排队。明确拒绝或本机写入失败时保留输入并抛错。 */
export async function sendCapture(input: ReturnType<typeof prepareCapture>): Promise<CaptureItem | null> {
  try {
    const result = await capturesApi.create(input)
    if (result?.id !== input.capture_id) throw new Error('未收到捕获确认')
    return result
  } catch (error) {
    if (!isLikelyNetworkError(error)) throw error
    await enqueueOfflineOp('capture_flash', input, input.capture_id)
    return null
  }
}

/** 接收待整理条目和操作参数，返回服务端结果或本机暂存标志。业务冲突、权限拒绝和队列失败均原样抛出。 */
export async function organizeCapture(item: CaptureItem, input: OrganizeInput) {
  const payload = { ...input, reopen_epoch: item.reopen_epoch, source_updated_at: item.source_updated_at }
  try {
    return await capturesApi.organize(item.id, payload)
  } catch (error) {
    if (!isLikelyNetworkError(error) || item.locked) throw error
    await enqueueOfflineOp('organize_capture', { ...payload, capture_id: item.id })
    return null
  }
}

/** 接收页面标识、选区文本及消息回调，返回完成信号。仅依据已保存版本标记完整段落，无法唯一定位时要求用户重选。 */
export async function captureSelection(noteId: string, text: string, notify: (message: string, error?: boolean) => void) {
  try {
    if (!text.trim()) throw new Error('请先选择段落内容')
    const source = await notesApi.get(noteId)
    if (source.locked) throw new Error('受保护页面不能直接整理')
    const result = await sendCapture(
      prepareCapture({ mode: 'manual', note_id: noteId, selection: text, source_updated_at: source.updated_at }),
    )
    if (result) window.dispatchEvent(new CustomEvent('notes:organize-selection', { detail: result.id }))
    else notify('已暂存本机，等待联网后加入收件箱')
  } catch (error) {
    notify((error as Error).message, true)
  }
}
