/**
 * 待交队列与普通只读副本采用不同的本机存储策略。待交正文及原件使用浏览器不可导出的设备密钥，
 * 避免原普通页被另一端加锁之后队列里仍留明文。此密钥不用于解锁任何受保护笔记，不同步、不备份。
 */
import { offlineGet, offlineTransaction } from './offlineDatabase'
import type { OfflineOp, StagedFile } from './offlineQueue'

type Sealed = { iv: Uint8Array<ArrayBuffer>; cipher: ArrayBuffer }
type FileHeader = { id: string; name: string; type: string; lastModified: number; url?: string }
export type StoredOp = Omit<OfflineOp, 'files' | 'payload' | 'lastError'> & {
  noteId?: string
  captureId?: string
  body: Sealed
  files: Sealed[]
}

/**
 * 为 scope 工作区加载不可导出的本地加密密钥。返回 CryptoKey，离开安全上下文时拒绝明文降级。
 * 并发标签页可能同时发现首次使用，生成候选密钥后在同一写事务里重新检查，只有先提交的一把有效。
 */
async function deviceKey(scope: string): Promise<CryptoKey> {
  if (!crypto.subtle) throw new Error('请使用 HTTPS 或 localhost 保护本机待交内容')
  const saved = await offlineGet<CryptoKey>(scope, 'keys', 'outbox-v1')
  if (saved) return saved
  let key = await crypto.subtle.generateKey({ name:'AES-GCM', length:256 }, false, ['encrypt','decrypt'])
  await offlineTransaction(scope, ['keys'], 'readwrite', tx => {
    const store = tx.objectStore('keys')
    const existing = store.get('outbox-v1')
    existing.onsuccess = () => {
      if (existing.result) key = existing.result
      else store.add(key,'outbox-v1')
    }
  })
  return key
}

/** 认证加密 bytes 字节，key 为设备密钥，binding 为工作区和操作上下文。返回独立随机数及密文，失败抛错。 */
async function seal(key: CryptoKey, binding: string, bytes: ArrayBuffer): Promise<Sealed> {
  const iv = crypto.getRandomValues(new Uint8Array(12))
  const cipher = await crypto.subtle.encrypt({ name:'AES-GCM', iv, additionalData:new TextEncoder().encode(binding) },key,bytes)
  return { iv,cipher }
}

/** 使用 key 及 binding 验证 sealed 密文，返回原始字节。密钥或关联操作不匹配时拒绝读取。 */
async function unseal(key: CryptoKey, binding: string, sealed: Sealed): Promise<ArrayBuffer> {
  return crypto.subtle.decrypt({ name:'AES-GCM', iv:sealed.iv, additionalData:new TextEncoder().encode(binding) },key,sealed.cipher)
}

/**
 * 将 scope 内的 op 转成磁盘记录，返回密文及最小依赖索引。old 是上次同一操作的快照，
 * 上传进度变化时原件字节不可变，因此只重新加密小型清单。任何错误中止写入。
 */
export async function sealOperation(scope: string, op: OfflineOp, old?: StoredOp): Promise<StoredOp> {
  const key = await deviceKey(scope)
  const { payload, files, lastError, ...summary } = op
  const binding = JSON.stringify([scope,op.opId,op.kind])
  const headers: FileHeader[] = files.map(({id,file,url}) => ({ id,name:file.name,type:file.type,lastModified:file.lastModified,url }))
  const body = await seal(key,binding,new TextEncoder().encode(JSON.stringify({ payload,headers,lastError })).buffer)
  const encrypted: Sealed[] = []
  for (let i = 0; i < files.length; i++) {
    encrypted.push(old?.files[i] || await seal(key,binding + ':' + files[i].id, await files[i].file.arrayBuffer()))
  }
  return { ...summary, noteId:payload.note_id as string | undefined, captureId:payload.capture_id as string | undefined, body, files:encrypted }
}

/** 解开 scope 内的记录 row，返回内存操作。认证失败直接保留原记录并抛错，不能把损坏数据当作空队列。 */
export async function openOperation(scope: string, row: StoredOp): Promise<OfflineOp> {
  const key = await deviceKey(scope)
  const { body, files, noteId, captureId, ...summary } = row
  const binding = JSON.stringify([scope,row.opId,row.kind])
  const { payload, headers, lastError } = JSON.parse(new TextDecoder().decode(await unseal(key,binding,body)))
  const originals: StagedFile[] = []
  for (let i = 0; i < files.length; i++) {
    const header: FileHeader = headers[i]
    const bytes = await unseal(key,binding + ':' + header.id,files[i])
    originals.push({ id:header.id, url:header.url, file:new File([bytes],header.name,{ type:header.type,lastModified:header.lastModified }) })
  }
  return { ...summary, payload, files:originals, lastError }
}
