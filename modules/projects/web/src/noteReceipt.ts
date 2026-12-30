/** 项目侧按公开消息核对笔记写入结果。只把可导航标识返回界面，原文不进入项目草稿或同步载荷。 */
export interface NoteCreation {
  id: string
  parent_id?: string
  title: string
  icon?: string
  markdown: string
}

/** 笔记能力返回的最小核对字段。旧版本可能没有明确的核对标记。 */
export interface NoteReceipt {
  id: string
  parent_id?: string
  title: string
  icon: string
  content: string
  locked: boolean
  deleted_at?: string
  verified_create?: boolean
}

/** 接收 value（待核对字符串），返回与笔记所有者一致的首尾去空白结果，无外部错误。
 * 只从两端扫描，避免长段落的连续空白触发重复匹配。字节序标记属于正文，不能用浏览器默认裁剪规则删去。
 */
function trimmed(value: string): string {
  const space = /\p{White_Space}/u
  let start = 0
  let end = value.length
  while (start < end && space.test(value.charAt(start))) start++
  while (end > start && space.test(value.charAt(end - 1))) end--
  return value.slice(start, end)
}

/** 接收 req（创建请求）与 result（能力回执），返回已核对的标识。旧提供者、目标不符或正文漂移均抛错。
 * 对齐提供者的 Unicode 空白裁剪和单个尾换行，避免不同目录下的同名页面或被修改的报告冒充本次结果。
 */
export function confirmedNote(req: NoteCreation, result: NoteReceipt): { id: string } {
  if (!req.id || result.verified_create !== true || result.locked !== false || result.deleted_at != null ||
      result.id !== req.id || (result.parent_id ?? '') !== (req.parent_id ?? '') ||
      result.title !== trimmed(req.title) || result.icon !== trimmed(req.icon ?? '') ||
      result.content !== trimmed(req.markdown) + '\n') {
    throw new Error('创建回执未通过核对，请先查看原目录')
  }
  return { id: result.id }
}
