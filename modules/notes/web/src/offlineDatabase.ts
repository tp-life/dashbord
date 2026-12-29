/**
 * IndexedDB 按当前站点与已验证的工作区、用户、客户端建库。缓存与未提交队列分开存储，
 * 缓存清理不打开待交表的写事务。本地索引及回执不跨设备同步，业务提交仍走笔记原写入接口。
 */
import { currentWorkspace } from './offlineIdentity'

export type OfflineTable = 'pages' | 'captures' | 'outbox' | 'receipts' | 'keys' | 'drafts'

/**
 * 打开 scope（字符串）对应数据库，返回连接 Promise。版本升级由 IndexedDB 排他执行，
 * 初始化失败、用户阻止存储或升级被其他窗口阻塞时抛错，不降级为易丢失的内存队列。
 */
function openDatabase(scope: string): Promise<IDBDatabase> {
  currentWorkspace(scope)
  return new Promise((resolve, reject) => {
    const req = indexedDB.open('dashbord:notes:offline:v1:' + scope, 2)
    req.onupgradeneeded = () => {
      // 浏览器端第二版仅追加大草稿表，旧版缓存、加密操作与设备密钥均原位保留。
      for (const table of ['pages', 'captures', 'outbox', 'receipts', 'keys', 'drafts']) {
        if (!req.result.objectStoreNames.contains(table)) req.result.createObjectStore(table)
      }
    }
    req.onsuccess = () => resolve(req.result)
    req.onerror = () => reject(req.error)
    req.onblocked = () => reject(new Error('请关闭其他旧版笔记窗口再重试'))
  })
}

/**
 * 在 scope 库的 tables 表集合上按 mode 模式执行同步排队的 run 回调。
 * 返回事务完成信号，失败向调用方传播原始异常。必须等 oncomplete 才能向用户显示写入成功；
 * 事务期间不允许等待网络，防止浏览器在异步请求间隙提前提交。
 */
export async function offlineTransaction(
  scope: string,
  tables: OfflineTable[],
  mode: IDBTransactionMode,
  run: (tx: IDBTransaction) => void,
): Promise<void> {
  const db = await openDatabase(scope)
  try {
    currentWorkspace(scope)
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(tables, mode)
      tx.oncomplete = () => resolve()
      tx.onabort = () => reject(tx.error || new Error('离线写入已取消'))
      try {
        run(tx)
      } catch (error) {
        tx.abort()
        reject(error)
      }
    })
    currentWorkspace(scope)
  } finally {
    db.close()
  }
}

/** 从 scope 指定的 table 表按字符串 id 读取单项。返回记录或 undefined，权限、存储异常向上传递。 */
export async function offlineGet<T>(scope: string, table: OfflineTable, id: string): Promise<T | undefined> {
  let request!: IDBRequest
  await offlineTransaction(scope, [table], 'readonly', tx => { request = tx.objectStore(table).get(id) })
  return request.result
}

/** 以只读快照获取 scope 库中 table 表的全部记录，返回数组，存储不可用时抛错。 */
export async function offlineAll<T>(scope: string, table: OfflineTable): Promise<T[]> {
  let request!: IDBRequest
  await offlineTransaction(scope, [table], 'readonly', tx => { request = tx.objectStore(table).getAll() })
  return request.result
}

/** 将 value 值写入 scope 库的 table 表 id 键。返回事务完成信号；容量不足、无法序列化时抛错。 */
export function offlinePut(scope: string, table: OfflineTable, id: string, value: unknown): Promise<void> {
  return offlineTransaction(scope, [table], 'readwrite', tx => { tx.objectStore(table).put(value, id) })
}
