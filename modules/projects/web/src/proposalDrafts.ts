/** 本机建单草稿只保存未提交的用户输入。独立密文不进入任务待发队列，也不保存预览、账号和执行票据。 */
import type { Proposal } from './api'
import type { DraftAccess } from './taskDraftVault'

export type ProposalText = Proposal & { body: string }
export type ProposalDraft = { name: string; sealed: string; text: ProposalText; saved: number }
const encoder = new TextEncoder()

/** 接收 access（工作区密钥）与 source（项目来源摘要），返回隔离的本地键前缀，无异常。 */
function prefix(access: DraftAccess, source: string) {
  return 'dashbord.projects.proposal.v1.' + access.scope + '.' + source + '.'
}

/** 接收 access（本机密钥）、source（来源摘要）、text（表单值）和 storage（浏览器存储），返回新草稿，空间不足或加密失败时抛错。
 * 不覆盖上一份记录，避免两个窗口同时保存时丢失改动。分块编码长正文，防止超出函数调用参数限制。
 */
export async function saveProposalDraft(access: DraftAccess, source: string, text: ProposalText, storage: Storage = localStorage): Promise<ProposalDraft> {
  const name = prefix(access, source) + crypto.randomUUID()
  // 只提取协议中的编辑字段，防止调用者附带预览或执行凭据。
  const { title, body, source_branch, target_branch, draft } = text
  text = { title, body, source_branch, target_branch, draft }
  const saved = Date.now()
  const iv = crypto.getRandomValues(new Uint8Array(12))
  const cipher = await crypto.subtle.encrypt({ name: 'AES-GCM', iv, additionalData: encoder.encode(name) },
    access.key, encoder.encode(JSON.stringify({ text, saved })))
  const bytes = new Uint8Array(cipher)
  let raw = String.fromCharCode(...iv)
  for (let pos = 0; pos < bytes.length; pos += 8192) raw += String.fromCharCode(...bytes.subarray(pos, pos + 8192))
  const sealed = btoa(raw)
  storage.setItem(name, sealed)
  return { name, saved, text, sealed }
}

/** 接收 access（本机密钥）、source（项目来源）及 storage（浏览器存储），返回按时间倒序的可读草稿和异常数量。
 * 损坏、错位或其他版本的记录保留原样，恢复只返回编辑字段，不接受持久化请求地址和执行动作。
 */
export async function loadProposalDrafts(access: DraftAccess, source: string, storage: Storage = localStorage) {
  const entries: ProposalDraft[] = []
  let unreadable = 0
  for (const name of Object.keys(storage)) {
    if (!name.startsWith(prefix(access, source))) continue
    try {
      const sealed = storage.getItem(name)
      if (!sealed) continue
      const bytes = Uint8Array.from(atob(sealed), c => c.charCodeAt(0))
      const raw = await crypto.subtle.decrypt({ name: 'AES-GCM', iv: bytes.slice(0, 12), additionalData: encoder.encode(name) },
        access.key, bytes.slice(12))
      const { text, saved } = JSON.parse(new TextDecoder().decode(raw))
      const { source_branch, target_branch, title, draft, body } = text
      if (!Number.isSafeInteger(saved) || typeof draft !== 'boolean' ||
          [source_branch, target_branch, title, body].some(field => typeof field !== 'string')) throw new Error('草稿字段无效')
      entries.push({ name, sealed, saved, text: { source_branch, target_branch, title, draft, body } })
    } catch { unreadable++ }
  }
  entries.sort((a, b) => b.saved - a.saved)
  return { entries, unreadable }
}

/** 仅从 storage（浏览器存储）移除 entry（用户选中的草稿）对应原值，无返回值。其他窗口改写过的记录保持不动，存储禁用时抛错。 */
export function removeProposalDraft(entry: ProposalDraft, storage: Storage = localStorage) {
  if (storage.getItem(entry.name) === entry.sealed) storage.removeItem(entry.name)
}
