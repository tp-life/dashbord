/**
 * 本机受保护草稿。仅解锁成功后导入不可导出的会话子密钥，锁定和离页时由页面释放。
 * 未确认输入、精确光标和密钥都属于本机状态，禁止通过笔记偏好、同步或备份传递。
 */
import { lockApi } from './api'
import type { PersistedNoteDraft } from './draftStore'
import { offlineScope } from './offlineIdentity'
import { readDraftData, removeDraftData, writeDraftData } from './draftCapacity'

const prefix = 'dashbord_notes_v2_sealed_draft:'
const writing = new Map<string, Promise<boolean>>()

/** 由 noteId（string，页面标识）生成独立存储键，返回 string。无已确认身份时返回空串，拒绝写共享区。 */
export function protectedKey(noteId: string): string {
  const scope = offlineScope()
  return scope ? prefix + scope + ':' + noteId : ''
}

/** 将 bytes（Uint8Array，二进制密文）分块转换为 base64 字符串，避免长文触发函数参数上限。内存不足会抛错。 */
function encode(bytes: Uint8Array): string {
  let out = ''
  for (let i = 0; i < bytes.length; i += 8192) out += String.fromCharCode(...bytes.subarray(i, i + 8192))
  return btoa(out)
}

/** 将 text（string，base64 字段）解码为字节数组，无效编码抛错，由外层统一反馈。 */
function decode(text: string) {
  return Uint8Array.from(atob(text), c => c.charCodeAt(0))
}

/** 获取 id（string，页面标识）的非导出 CryptoKey。失锁、网络或 WebCrypto 不可用时拒绝 Promise。 */
export async function getDraftKey(id: string): Promise<CryptoKey> {
  const { key } = await lockApi.draftKey(id)
  return crypto.subtle.importKey('raw', decode(key), 'AES-GCM', false, ['encrypt', 'decrypt'])
}

/** 使用 key（CryptoKey，会话子密钥）保护 draft（PersistedNoteDraft，完整基线与补丁）。
 * 返回 Promise<boolean>，失败时保留上次密文，绝不将明文作为降级方案。 */
export function sealDraft(draft: PersistedNoteDraft, key: CryptoKey): Promise<boolean> {
  const name = protectedKey(draft.noteId)
  if (!name) return Promise.resolve(false)
  const iv = crypto.getRandomValues(new Uint8Array(12))
  const coder = new TextEncoder()
  const pending: Promise<boolean> = crypto.subtle.encrypt(
    { name: 'AES-GCM', iv, additionalData: coder.encode(name) }, key, coder.encode(JSON.stringify(draft)),
  ).then(bytes => {
    // 密文完成顺序与键入顺序无关。只允许同一工作区的最新一次写入落盘，保存确认后也不能复活。
    if (writing.get(name) !== pending || name !== protectedKey(draft.noteId)) return false
    return writeDraftData(name, JSON.stringify({ v: 1, iv: encode(iv), sealed: encode(new Uint8Array(bytes)) }))
  }).catch(() => false).finally(() => {
    if (writing.get(name) === pending) writing.delete(name)
  })
  writing.set(name, pending)
  return pending
}

/** 删除 id（string，页面标识）的本机密文并阻止在途加密回写，无返回值，存储错误由调用方处理。 */
export function clearProtectedDraft(id: string): void {
  const name = protectedKey(id)
  writing.delete(name)
  if (name) removeDraftData(name)
}

/** 以 key（CryptoKey，会话密钥）恢复 id（string，页面标识）的草稿或返回 null。格式、身份及认证失败时抛错，保留原密文。 */
export async function openDraft(id: string, key: CryptoKey): Promise<PersistedNoteDraft | null> {
  const name = protectedKey(id)
  if (!name) return null
  await writing.get(name)
  const raw = await readDraftData(name)
  if (!raw) return null
  const value = JSON.parse(raw)
  if (value.v !== 1) throw new Error('密文版本不受支持')
  const data = await crypto.subtle.decrypt({
    name: 'AES-GCM', iv: decode(value.iv), additionalData: new TextEncoder().encode(name),
  }, key, decode(value.sealed))
  const draft = JSON.parse(new TextDecoder().decode(data))
  if (name !== protectedKey(id) || draft.noteId !== id || !draft.patch || typeof draft.seq !== 'number') throw new Error('草稿身份校验失败')
  return draft
}
