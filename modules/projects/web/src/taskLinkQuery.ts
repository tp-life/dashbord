/** 反查仅使用当前平台行的可核对信息。提交、同名分支、标题和展示编号都不能替代平台对象标识。 */
export type LinkTarget = {
  kind: 'review' | 'ci'
  source?: string
  object?: string
  page: string
}

/** 接收 target（平台列表行），返回待发送的只读定位参数。缺失来源或无法确认任何定位方式时返回空。
 * 保留平台给出的十进制字符串，不将超出安全范围的数字转回字符串。手工页拒绝凭据和临时查询参数。
 */
export function taskLinkQuery(target: LinkTarget) {
  if (!target.source || !/^[a-f0-9]{64}$/.test(target.source)) return
  const object = target.object ?? ''
  if (typeof object !== 'string' || (object && (!/^[1-9][0-9]{0,18}$/.test(object) || (object.length === 19 && object > '9223372036854775807')))) return
  let page = ''
  if (/^https:\/\/[^/?#@\s]+\/[^?#\s]+$/.test(target.page) && !target.page.includes('\\') &&
      new TextEncoder().encode(target.kind + ':' + target.page).length <= 256) {
    try {
      const parsed = new URL(target.page)
      if (!parsed.username && !parsed.password && parsed.pathname !== '/') page = target.page
    } catch { /* 无效页面不能充当关联，仍允许核对平台对象。 */ }
  }
  if (!object && !page) return
  return { kind: target.kind, source: target.source, object_id: object, page }
}
