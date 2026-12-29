/**
 * 笔记离线副本只保留普通页面及其同站点原件。策略和下载进度属于设备缓存，不参与备份及同步；
 * 用户修改由独立队列提交原业务接口，沿用服务端同步、修订和备份机制。
 */
import type { CaptureItem, Note, QuickAccessResponse } from './api'
import { api } from './runtime'
import { currentWorkspace, offlineScope, verifyOfflineScope } from './offlineIdentity'
import { offlineAll, offlineGet, offlineTransaction } from './offlineDatabase'
import { listOfflineOps } from './offlineQueue'

export { enqueueOfflineOp, flushOfflineOps, listOfflineOps, offlineID, type OfflineOp } from './offlineQueue'

export type OfflinePolicyMode = 'on_demand' | 'folders' | 'full'
export interface OfflinePolicy {
  mode: OfflinePolicyMode
  folderIds: string[]
  lastSyncedAt: number
  cachedCount: number
  targetCount: number
  cachedBytes: number
  missingAssets: number
  shellReady: boolean
}

export interface CachedPage {
  note: Note
  files: Record<string, Blob>
  bytes: number
  missing: number
}

const policyPrefix = 'dashbord:notes:cache-policy:'
const emptyPolicy: OfflinePolicy = {
  mode: 'on_demand', folderIds: [], lastSyncedAt: 0, cachedCount: 0, targetCount: 0, cachedBytes: 0, missingAssets: 0, shellReady: false,
}

/** 无参数，返回当前身份的下载策略。禁用存储或旧版记录无法解析时，回退未启用状态。 */
export function loadOfflinePolicy(): OfflinePolicy {
  try {
    return { ...emptyPolicy, ...JSON.parse(localStorage.getItem(policyPrefix + offlineScope()) || '{}') }
  } catch {
    return { ...emptyPolicy }
  }
}

/** 保存策略 p 和覆盖统计到 scope 工作区。无返回值，身份过期、存储已满时抛错，避免误报准备完成。 */
function savePolicy(scope: string, p: OfflinePolicy): void {
  currentWorkspace(scope)
  localStorage.setItem(policyPrefix + scope, JSON.stringify(p))
}

/** 检查 n 是否是允许持久化的普通页面，返回布尔值。即使服务端提供了临时解锁结果也不能落盘。 */
function ordinary(n: Note): boolean {
  return !n.locked && !n.unlocked && !n.deleted_at
}

/** 无参数，获取完整目录元数据，不依赖当前在线工作区已经翻到第几页。返回普通页数组，网络错误向上传递。 */
export async function offlineCatalog(): Promise<Note[]> {
  const result = await api<{ notes: Note[] }>('/api/notes')
  return (result.notes || []).filter(ordinary)
}

/** 从 scope 库读取页面及原件，返回普通页面数组。锁定身份时返回空列表，存储故障抛错。 */
export async function cachedPages(scope = offlineScope()): Promise<CachedPage[]> {
  return scope ? (await offlineAll<CachedPage>(scope, 'pages')).filter(row => ordinary(row.note)) : []
}

/** 读取当前身份离线收件箱，无参数，返回未整理条目数组，存储不可用时抛错。 */
export async function cachedInbox(): Promise<CaptureItem[]> {
  return offlineScope() ? offlineAll<CaptureItem>(offlineScope(), 'captures') : []
}

/** 删除指定 ids（页面编号数组）及其收件箱投影，返回事务完成信号。加锁后必须同步清理，在存储失败时报告错误。 */
export async function discardCachedNotes(ids: string[], scope = offlineScope()): Promise<void> {
  if (!scope || !ids.length) return
  const removed = new Set(ids)
  await offlineTransaction(scope, ['pages', 'captures','keys'], 'readwrite', tx => {
    // 窗口 A 下载大附件时窗口 B 可能加锁或清理。记录撤销时刻，禁止先前启动的下载在清理后重新投影。
    for (const id of ids) {
      tx.objectStore('keys').put(Date.now(),'revoked:' + id)
      tx.objectStore('pages').delete(id)
    }
    const cursor = tx.objectStore('captures').openCursor()
    cursor.onsuccess = () => {
      const row = cursor.result
      if (!row) return
      if (removed.has(row.value.note_id)) row.delete()
      row.continue()
    }
  })
}

/** 对 scope 库重新授权。返回当前可见目录，用户撤销权限、远端删除或加锁后先移除旧副本，再允许访问。 */
export async function reconcileOfflinePages(scope: string): Promise<Note[]> {
  const notes = await offlineCatalog()
  const allowed = new Set(notes.map(n => n.id))
  const cached = await cachedPages(scope)
  await discardCachedNotes(cached.filter(p => !allowed.has(p.note.id)).map(p => p.note.id), scope)
  return notes
}

/** 根据 p 的策略从目录 notes 选取目标，返回页面数组；最近访问查询失败不会假装得到完整名单。 */
async function chooseTargets(notes: Note[], p: OfflinePolicy): Promise<Note[]> {
  if (p.mode === 'full') return notes
  if (p.mode === 'on_demand') {
    const access = await api<QuickAccessResponse>('/api/notes/quick-access?recent_limit=30')
    const recent = new Set((access.recent || []).map(item => item.note_id))
    for (const n of [...notes].sort((a,b) => b.updated_at.localeCompare(a.updated_at)).slice(0, 30)) recent.add(n.id)
    return notes.filter(n => n.pinned || recent.has(n.id))
  }
  if (!p.folderIds.length) throw new Error('请至少选择一个离线目录')
  const selected = new Set(p.folderIds)
  const parents = new Map(notes.map(n => [n.id, n.parent_id]))
  return notes.filter(n => {
    // 祖先环只停止当前链，不能靠固定最大深度截断合法的多级目录。
    const visited = new Set<string>()
    for (let id = n.id; id && !visited.has(id); id = parents.get(id) || '') {
      if (selected.has(id)) return true
      visited.add(id)
    }
    return false
  })
}

/**
 * 将 scope 下的普通 note 及可选同站点附件写入一条记录。download 为真时仅从笔记原件路由获取，
 * started 是请求开始时间戳，用于拒绝加锁前发出的旧请求。禁止自动向外部图床请求数据。
 * 返回写入完成信号，缺失附件计数，身份或配额错误向上传递。
 */
export async function cachePage(scope: string, note: Note, download = false, started = Date.now()): Promise<void> {
  if (!scope) return
  if (!ordinary(note)) return discardCachedNotes([note.id], scope)
  const old = await offlineGet<CachedPage>(scope, 'pages', note.id)
  const p = loadOfflinePolicy()
  if (!download && !old && (!p.lastSyncedAt || p.mode === 'folders')) return
  const files: Record<string, Blob> = {}
  const urls = new Set(note.content.match(/\/api\/notes\/assets\/[A-Za-z0-9_-]+\.[A-Za-z0-9]+/g) || [])
  let missing = (note.content.match(/!\[[^\]]*\]\(https?:\/\//g) || []).length
  let bytes = new Blob([JSON.stringify(note)]).size
  for (const url of urls) {
    let blob = old?.files[url]
    if (!blob && download) {
      currentWorkspace(scope)
      const res = await fetch(url, { cache: 'no-store', redirect: 'error', signal: AbortSignal.timeout(30000) }).catch(() => null)
      if (res?.ok) blob = await res.blob()
    }
    if (blob) {
      files[url] = blob
      bytes += blob.size
    } else missing++
  }
  await offlineTransaction(scope, ['pages','keys'], 'readwrite', tx => {
    const revoked = tx.objectStore('keys').get('revoked:' + note.id)
    const pages = tx.objectStore('pages')
    const latest = pages.get(note.id)
    latest.onsuccess = () => {
      if (revoked.result >= started || latest.result?.note.updated_at > note.updated_at) return
      pages.put({ note, files, bytes, missing },note.id)
    }
  })
}

/** 按当前 scope 重算已提交到磁盘的覆盖量。无参数时读取本机策略，返回最新统计，存储失败抛错。 */
export async function offlineCoverage(p = loadOfflinePolicy(), scope = offlineScope()): Promise<OfflinePolicy> {
  const pages = await cachedPages(scope)
  return {
    ...p, cachedCount: pages.length, cachedBytes: pages.reduce((sum,x) => sum + x.bytes, 0),
    missingAssets: pages.reduce((sum,x) => sum + x.missing, 0),
  }
}

/**
 * 检查本机冷启动所需的入口、样式及预加载脚本。无参数，返回就绪状态，开发环境或禁用存储时为假。
 * 此处只读取工作台 Service Worker 的公共静态资源，永远不把 API 响应写入浏览器通用缓存。
 */
async function checkShell(): Promise<boolean> {
  if (!window.isSecureContext || !navigator.serviceWorker || !window.caches) return false
  try {
    const ready = await Promise.race([navigator.serviceWorker.ready, new Promise<null>(resolve => setTimeout(() => resolve(null),5000))])
    const shell = await caches.match('/')
    if (!ready || !shell?.ok) return false
    const html = await shell.text()
    const urls = [...html.matchAll(/(?:src|href)="(\/assets\/[^"]+\.(?:css|js))"/g)].map(match => match[1])
    if (!urls.length) return false
    for (const url of urls) if (!(await caches.match(url))?.ok) return false
    return true
  } catch {
    return false
  }
}

/**
 * 以策略 policy 预热当前完整目录。返回实际覆盖结果；失败保留上次成功时间和已下载的单页，
 * 下一次只重试发生变化或附件不全的记录。用户未交内容及其依赖页不参与驱逐。
 */
export async function warmOfflineCache(policy: OfflinePolicy): Promise<OfflinePolicy> {
  const scope = await verifyOfflineScope()
  const targets = await chooseTargets(await reconcileOfflinePages(scope), policy)
  const keep = new Set(targets.map(n => n.id))
  const previous = new Map((await cachedPages(scope)).map(p => [p.note.id, p]))
  // 小批并发，避免大库同时在内存里展开全部正文和文件。
  for (let i = 0; i < targets.length; i += 4) {
    await Promise.all(targets.slice(i, i + 4).map(async n => {
      currentWorkspace(scope)
      const row = previous.get(n.id)
      if (row && !row.missing && row.note.updated_at === n.updated_at) return
      const started = Date.now()
      const full = await api<Note>('/api/notes/' + encodeURIComponent(n.id))
      await cachePage(scope, full, true, started)
      if (!ordinary(full)) keep.delete(n.id)
    }))
  }
  // 收件箱按每页一百条返回，整库与目录模式都不能只下载第一屏。
  const items: CaptureItem[] = []
  for (let offset = 0; ; offset += 100) {
    currentWorkspace(scope)
    const page = await api<{ items: CaptureItem[] }>('/api/notes/captures?status=pending&source=all&offset=' + offset)
    if (!page.items?.length) break
    items.push(...page.items)
    if (page.items.length < 100) break
  }
  for (const id of await pendingPages(scope)) keep.add(id)
  await discardCachedNotes([...previous.keys()].filter(id => !keep.has(id)), scope)
  await offlineTransaction(scope, ['captures'], 'readwrite', tx => {
    const box = tx.objectStore('captures')
    box.clear()
    for (const item of items || []) {
      if (!item.locked && keep.has(item.note_id)) box.put(item, item.id)
    }
  })
  const shellReady = await checkShell()
  const next = await offlineCoverage({ ...policy, shellReady, lastSyncedAt: Date.now(), targetCount: targets.length }, scope)
  savePolicy(scope, next)
  return next
}

/** 获取 scope 中未交操作引用的页面 ID 集合。读取失败直接停止清理，避免驱逐依赖。 */
async function pendingPages(scope: string): Promise<Set<string>> {
  const keep = new Set<string>()
  for (const op of await listOfflineOps(scope)) {
    for (const field of ['note_id', 'target_note_id', 'parent_id']) {
      const id = op.payload[field]
      if (typeof id === 'string') keep.add(id)
    }
    if (op.payload.capture_id) {
      const item = await offlineGet<CaptureItem>(scope, 'captures', String(op.payload.capture_id))
      if (item) keep.add(item.note_id)
    }
  }
  return keep
}

/** 无参数，清理不关联草稿或待提交操作的副本。返回新的覆盖统计，事务失败保留原策略。 */
export async function clearRebuildableOfflineCache(): Promise<OfflinePolicy> {
  const scope = offlineScope()
  const keep = await pendingPages(scope)
  const pages = await cachedPages(scope)
  await discardCachedNotes(pages.filter(p => !keep.has(p.note.id)).map(p => p.note.id), scope)
  const next = await offlineCoverage({ ...loadOfflinePolicy(), targetCount: 0, lastSyncedAt: 0 }, scope)
  savePolicy(scope, next)
  return next
}

/** 网络错误时返回 scope 中匹配 q 的普通页面，HTTP 权限错误始终抛回原异常 err，不允许从缓存绕过。 */
export async function fallbackList(scope: string, q: string, err: unknown): Promise<Note[]> {
  if (!scope || !(err instanceof TypeError || (err as { timeout?: boolean })?.timeout)) throw err
  const pages = await cachedPages(scope)
  return pages.map(row => row.note).filter(n => !q || [n.title,n.content,...(n.tags || [])].join('\n').toLowerCase().includes(q.toLowerCase()))
}

/** 包装在线读取 request，成功时按策略缓存，在纯网络故障时回退 scope 中 id 对应副本，否则保留原异常。 */
export async function offlineAwareRead(scope: string, id: string, request: Promise<Note>): Promise<Note> {
  try {
    const started = Date.now()
    const n = await request
    if (scope && (loadOfflinePolicy().lastSyncedAt || !ordinary(n))) await cachePage(scope,n,false,started).catch(() => {})
    return n
  } catch (err) {
    if (scope && (err instanceof TypeError || (err as { timeout?: boolean })?.timeout)) {
      const cached = await offlineGet<CachedPage>(scope, 'pages', id)
      if (cached && ordinary(cached.note)) return cached.note
    }
    throw err
  }
}
