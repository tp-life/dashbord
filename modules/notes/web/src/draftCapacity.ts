/**
 * 单篇正文可以达到 4 MiB，三方合并还需要保留原始版本。大草稿放在本机独立的 IndexedDB 表，
 * localStorage 只保存随机指针。待交草稿不会被离线缓存清理删除，也不随正式笔记备份。
 * 加锁草稿调用本层前已完成认证加密，两个存储位置都不会接收受保护的明文。
 */
import { offlineScope } from './offlineIdentity'
import { offlineGet, offlinePut, offlineTransaction } from './offlineDatabase'

const marker = '@notes-draft:'
const pending = new Map<string, Promise<boolean>>()

/** 清理 scope（工作区）中 raw（前一个存储值）指向的旧副本。无返回值，失败只留下不可见的旧版本。 */
function retire(scope: string, raw: string | null): void {
  if (!scope || !raw?.startsWith(marker)) return
  void offlineTransaction(scope, ['drafts'], 'readwrite', tx => {
    tx.objectStore('drafts').delete(raw)
  }).catch(() => { /* 不可因旧版本回收失败而撤销新版本的提交。 */ })
}

/** 清除 name（已隔离的草稿键）并使尚未完成的异步写入失效。无返回值，存储异常交调用方处理。 */
export function removeDraftData(name: string): void {
  pending.delete(name)
  const before = localStorage.getItem(name)
  localStorage.removeItem(name)
  retire(offlineScope(), before)
}

/** 保存 name（工作区键）对应的 data（普通 JSON 或密文封装），返回同步结果或异步提交结果。
 * 小草稿仍能在页面即将关闭时同步保存。大稿的每次写入使用独立版本，事务失败不替换原指针。
 */
export function writeDraftData(name: string, data: string): boolean | Promise<boolean> {
  const scope = offlineScope()
  if (!scope || !name) return false
  pending.delete(name)
  const before = localStorage.getItem(name)
  if (data.length < 1024 * 1024) {
    try {
      localStorage.setItem(name, data)
      retire(scope, before)
      return true
    } catch { /* 同站点共享配额，剩余空间不足时也使用大草稿通道。 */ }
  }
  const pointer = marker + crypto.randomUUID()
  const job: Promise<boolean> = offlinePut(scope, 'drafts', pointer, data).then(() => {
    // 保存确认、切换工作区、其他窗口更新或后续输入都优先于已过期的请求。
    if (pending.get(name) !== job || scope !== offlineScope() || localStorage.getItem(name) !== before) {
      retire(scope, pointer)
      return false
    }
    localStorage.setItem(name, pointer)
    retire(scope, before)
    return true
  }).catch(() => {
    retire(scope, pointer)
    return false
  }).finally(() => {
    if (pending.get(name) === job) pending.delete(name)
  })
  pending.set(name, job)
  return job
}

/** 读取 name（已隔离的键），返回正文封装或 null。指针缺失或读取中发生并发修改时拒绝以空白稿覆盖。 */
export async function readDraftData(name: string): Promise<string | null> {
  const scope = offlineScope()
  if (!scope || !name) return null
  if (pending.has(name)) await pending.get(name)
  const raw = localStorage.getItem(name)
  if (!raw?.startsWith(marker)) return raw
  const data = await offlineGet<string>(scope, 'drafts', raw)
  if (!data || scope !== offlineScope() || localStorage.getItem(name) !== raw) throw new Error('本机草稿无法读取或已变化，请重新打开笔记')
  return data
}
