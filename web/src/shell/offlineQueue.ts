/** 快速捕手的本机待发记录不参与同步。写入成功后由笔记、日程或收藏原有适配器同步和备份。 */
import { api, type ApiError } from '../api.ts'

const routes = {
  note: '/api/notes/daily/append',
  todo: '/api/schedule/todos',
  event: '/api/schedule/events',
  collect: '/api/collect/items',
}
export type CaptureKind = 'note' | 'todo' | 'collect'
export type QueueKind = keyof typeof routes

export interface QuickParseDraft {
  kind: 'todo' | 'event'
  title: string
  planned_date?: string
  due_at?: string | null
  all_day?: boolean
  start_at?: string | null
  end_at?: string | null
  priority?: number
  est_minutes?: number
  remind_minutes?: number
  repeat?: string
  list_id?: string
  list_name?: string
  tags?: string[]
  ambiguous_tag?: string
}

export interface OfflineWriteItem {
  id: string
  kind: QueueKind
  body: string
  createdAt: number
}

/** 构造带稳定幂等键的请求。kind 为捕获类型，input 为原文，now 为采集时间，parsed 为统一解析草稿（A12）。返回待发项，非法输入抛错。 */
export function makeCapture(
  kind: CaptureKind,
  input: string,
  now = new Date(),
  parsed?: QuickParseDraft | null,
): OfflineWriteItem {
  const value = input.trim()
  if (!value) throw new Error('请先输入内容')
  let queueKind: QueueKind = kind
  let body: object
  if (kind === 'collect') {
    let link: URL
    try {
      link = new URL(value)
    } catch {
      throw new Error('请输入完整的网页地址')
    }
    if (!['https:', 'http:'].includes(link.protocol) || link.username || link.password)
      throw new Error('请输入不含凭据的网页地址')
    body = { kind: 'link', url: value, fetch_meta: true }
  } else if (kind === 'todo') {
    const nl = value.indexOf('\n')
    const remark = nl >= 0 ? value.slice(nl + 1).trim() : ''
    if (parsed && parsed.kind === 'event' && parsed.start_at && parsed.end_at) {
      queueKind = 'event'
      body = {
        title: parsed.title || value,
        description: remark,
        start_at: parsed.start_at,
        end_at: parsed.end_at,
        all_day: !!parsed.all_day,
        location: '',
        remind_minutes: parsed.remind_minutes ?? 10,
        repeat: parsed.repeat || 'none',
        repeat_until: null,
        note_id: '',
        project_id: '',
      }
    } else if (parsed) {
      body = {
        title: parsed.title || value,
        description: remark,
        list_id: parsed.list_id || '',
        priority: parsed.priority || 0,
        tags: parsed.tags || [],
        planned_date: parsed.planned_date || '',
        due_at: parsed.due_at ?? null,
        all_day: parsed.all_day ?? true,
        est_minutes: parsed.est_minutes || 0,
        remind_minutes: parsed.remind_minutes ?? -1,
        repeat: parsed.repeat || 'none',
      }
    } else {
      body = {
        title: nl >= 0 ? value.slice(0, nl).trim() : value,
        description: remark,
        list_id: '',
        priority: 0,
        remind_minutes: -1,
        repeat: 'none',
        tags: [],
      }
    }
  } else {
    // 在采集端确定日期，跨过午夜或切换时区后重放仍归入原来的每日笔记。
    const date = [now.getFullYear(), now.getMonth() + 1, now.getDate()].map((n) => String(n).padStart(2, '0')).join('-')
    body = { note: value, date, time: now.toTimeString().slice(0, 5) }
  }
  const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) => n.toString(16).padStart(2, '0')).join('')
  return { id, kind: queueKind, body: JSON.stringify(body), createdAt: now.getTime() }
}

/**
 * 打开待发库，按自动递增主键保持同毫秒的提交顺序。无参数，返回数据库连接，存储不可用时拒绝。
 * 由浏览器隔离站点，库内不保存口令、令牌或任意可执行请求路径。
 */
function openQueue(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open('dashbord-capture', 1)
    request.onupgradeneeded = () => request.result.createObjectStore('pending', { autoIncrement: true })
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => reject(request.error)
  })
}

/**
 * 对本机队列执行一次原子读取、追加或确认。参数 item 为新增记录或已送达的主键，省略时仅读。
 * 返回队头、主键与总数。容量不足或事务回滚抛错，禁止以覆盖旧记录的方式腾出空间。
 */
async function queue(item?: OfflineWriteItem | IDBValidKey) {
  const db = await openQueue()
  try {
    return await new Promise<{ entry?: OfflineWriteItem; key?: IDBValidKey; count: number }>((resolve, reject) => {
      const tx = db.transaction('pending', item === undefined ? 'readonly' : 'readwrite')
      const store = tx.objectStore('pending')
      const count = store.count()
      let head: IDBCursorWithValue | null = null
      count.onsuccess = () => {
        if (typeof item === 'object' && 'kind' in item) {
          if (count.result >= 100) {
            tx.abort()
            return
          }
          store.add(item)
        } else if (item !== undefined) store.delete(item)
        const request = store.openCursor()
        request.onsuccess = () => {
          head = request.result
        }
      }
      tx.oncomplete = () => resolve({ entry: head?.value, key: head?.key, count: count.result })
      tx.onabort = () => reject(tx.error || new Error('本机待发队列已满，请先重试'))
    })
  } finally {
    db.close()
  }
}

/** 用固定接口和原始幂等键提交 entry。返回异步完成信号，未获服务端确认时抛错并保留原记录。 */
async function deliver(entry: OfflineWriteItem) {
  if (!Object.hasOwn(routes, entry.kind)) throw new Error('未知的捕获类型')
  const result = await api<{ id?: string; item?: { id?: string }; note_id?: string }>(routes[entry.kind], {
    method: 'POST',
    headers: { 'Idempotency-Key': entry.id },
    body: entry.body,
    timeoutMs: 20000,
    redirect: 'error',
  }).catch((err: ApiError) => {
    if (err.status === 409 && err.message === 'module_disabled') {
      const label = { collect: '收藏', todo: '日程', event: '日程', note: '笔记' }[entry.kind]
      throw Object.assign(new Error('请先在工作台启用「' + label + '」模块'), { status: err.status })
    }
    if (err.status === 401) throw Object.assign(new Error('请先在工作台登录后再重试'), { status: err.status })
    throw err
  })
  // 反向代理可能以 200 返回登录页，必须核对业务实体标识后才能清除待发记录。
  const id = entry.kind === 'note' ? result?.note_id : entry.kind === 'collect' ? result?.item?.id : result?.id
  if (!id) throw new Error('未收到保存确认')
}

/** 顺序发送已入队的数据。无参数，返回剩余数量及错误说明。失败立即停止，避免越过未确认记录。 */
async function drain() {
  let current = await queue()
  while (current.entry && current.key !== undefined && navigator.onLine) {
    try {
      await deliver(current.entry)
    } catch (err) {
      return { count: current.count, error: (err as Error).message, blocked: current.entry.id }
    }
    await queue(current.key)
    current = await queue()
  }
  return { count: current.count, error: '', blocked: '' }
}

/** 在多窗口间串行执行 fn（异步任务），返回其结果并透传异常。无锁环境靠独立记录和服务端幂等防重。 */
function serialized<T>(fn: () => Promise<T>): Promise<T> {
  return navigator.locks ? navigator.locks.request('dashbord-capture', fn) : fn()
}

/** 网络恢复或手动重试。无参数，返回剩余数量和错误说明，浏览器存储不可用时拒绝。 */
export function flushOfflineQueue() {
  return serialized(drain)
}

/** 提交 entry（捕获记录），返回待发数量。明确拒绝的在线请求交还编辑器修正，网络错误才落盘。 */
export function submitCapture(entry: OfflineWriteItem) {
  return serialized(async () => {
    const { count } = await queue()
    if (!count && navigator.onLine) {
      try {
        await deliver(entry)
        return 0
      } catch (err) {
        const status = (err as ApiError).status
        if (status && status < 500) throw err
      }
    }
    await queue(entry)
    return count + 1
  })
}

/** 仅移除用户确认丢弃的失败记录。id 为此前展示的待发标识，返回异步完成信号，存储错误透传。
 * 其他窗口可能已提交队头，核对原标识和不可复用的自增键，避免误删下一条。
 */
export function discardFailedCapture(id: string) {
  return serialized(async () => {
    const current = await queue()
    if (current.entry?.id === id && current.key !== undefined) await queue(current.key)
  })
}
