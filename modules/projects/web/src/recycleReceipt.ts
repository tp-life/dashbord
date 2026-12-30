/** 回收站共用回执规则。业务已落库但同步登记待补时只提示，不重放写入。 */
type RecycleReceipt = { ok: boolean; warning?: string; sync_pending?: boolean }

/** 接收回收、恢复或清理接口的回执，返回提示文本。未明确确认或字段类型异常时抛错，由调用方重新核对。 */
export function recycleWarning(receipt: RecycleReceipt): string {
  if (receipt?.ok !== true || (receipt.warning !== undefined && typeof receipt.warning !== 'string') ||
      (receipt.sync_pending !== undefined && typeof receipt.sync_pending !== 'boolean')) {
    throw new Error('操作结果未确认，请刷新回收站后核对')
  }
  return receipt.warning?.trim() || (receipt.sync_pending ? '本机已保存，等待同步登记' : '')
}
