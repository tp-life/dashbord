/** 本机预检队列。只保留用户同意临时存放的输入与检查点。索引使用工作区和任务摘要，原文件名和路径不入库。
 * 任务不参加同步或备份，浏览器在一小时后拒绝读取并在下次访问时清理。取消和交付时删除输入。
 */
import { localKey, seal, unseal } from './localCopy'
import { api } from './runtime'
import { newID } from './shared'
import type { StudyIdentity } from './studyWorkspace'
import { units, type JobInput, type Checkpoint } from './previewWork'

type Envelope = { rev:string; expires:number; data:string }
const duration = 3600000
/** expired 接收已解密任务 job，按创建时间返回是否过期，不因重试或调整优先级延长授权，无异常。 */
export const expired = (job: Checkpoint) => job.created + duration <= Date.now()

/** identify 接收可选的预期工作区 scope 和取消信号 signal，返回本机身份。禁止在被撤销的身份下解密或自动换账号。 */
export async function identify(scope?: string, signal?: AbortSignal): Promise<StudyIdentity> {
  const data = await api<{ scope:string; key:string }>('/api/practice/preview-access', {
    signal, cache:'no-store', headers:scope ? { 'X-Practice-Scope':scope } : {},
  })
  if (!data.scope || scope && scope !== data.scope) throw new Error('请在原工作区开启任务')
  return { scope:data.scope, key:await localKey(data.key) }
}

/** access 接收只读或写入模式 mode 和同步登记请求的回调 start，返回事务完成信号。加密与网络均在事务外，
 * 避免浏览器自动提交空闲事务。读取失败、版本冲突、容量不足都保留原来完整的记录并交给界面提示。
 */
function access(mode: IDBTransactionMode, start:(heads:IDBObjectStore,inputs:IDBObjectStore)=>void) {
  return new Promise<void>((resolve,reject) => {
    const req = indexedDB.open('practice-preview-queue',1)
    req.onupgradeneeded = () => {
      req.result.createObjectStore('heads')
      req.result.createObjectStore('inputs')
    }
    req.onerror = () => reject(req.error)
    req.onsuccess = () => {
      const db = req.result
      const tx = db.transaction(['heads','inputs'],mode)
      tx.oncomplete = () => { db.close(); resolve() }
      tx.onabort = () => { db.close(); reject(new Error('任务已在其他页面变化或本机空间不足，请刷新任务')) }
      try { start(tx.objectStore('heads'),tx.objectStore('inputs')) } catch { tx.abort() }
    }
  })
}

/** listJobs 接收当前身份 owner，返回本工作区解密后的轻量进度。过期检查和双表清理共用写事务，不读取未选卡包。 */
export async function listJobs(owner: StudyIdentity) {
  const rows: [string,Envelope][] = []
  await access('readwrite',(heads,inputs) => {
    const req = heads.openCursor()
    req.onsuccess = () => {
      const cursor = req.result
      if (!cursor) return
      const key = String(cursor.key)
      const entry: Envelope = cursor.value
      if (entry.expires <= Date.now()) { cursor.delete(); inputs.delete(key) }
      else if (key.startsWith(owner.scope + '/')) rows.push([key,entry])
      cursor.continue()
    }
  })
  const jobs = await Promise.all(rows.map(([key,row]) => unseal<Checkpoint>(owner.key,key,row.data)))
  return jobs.filter(job => !expired(job)).sort((a,b) => Number(b.priority) - Number(a.priority) || a.created - b.created)
}

/** readInput 接收身份 owner、已看到的进度 job，返回当前任务的输入。先核对控制版本再解密，拒绝已取消、过期或换版的任务。 */
export async function readInput(owner: StudyIdentity, job: Checkpoint) {
  const key = owner.scope + '/' + job.id
  let data = ''
  await access('readonly',(heads,inputs) => {
    const req = heads.get(key)
    req.onsuccess = () => {
      if (req.result?.rev !== job.rev || expired(job)) return
      const body = inputs.get(key)
      body.onsuccess = () => { data = body.result }
    }
  })
  if (!data) throw new Error('原任务已变化，请刷新后核对')
  return unseal<JobInput>(owner.key,key + '/input',data)
}

/** saveJob 接收身份、带上版修订的候选 job 和仅新建时提供的输入 input 和可选清理标记 remove，返回提交后的检查点。并发控制与取消优先于迟到响应。
 * 结束时只留完成量和状态，取消、清理或交付不改变已有业务记录。创建与写入输入必须在同一事务内完成。
 */
export async function saveJob(owner: StudyIdentity, job: Checkpoint, input?: JobInput, remove = false) {
  const key = owner.scope + '/' + job.id
  const next = { ...job, rev:newID() }
  const ended = job.state === 'cancelled' || job.state === 'done'
  if (ended) { next.marks = []; delete next.reason; delete next.summary }
  const data = await seal(owner.key,key,next)
  const raw = input && await seal(owner.key,key + '/input',input)
  await access('readwrite',(heads,inputs) => {
    const req = heads.get(key)
    req.onsuccess = () => {
      if (expired(job) || (raw ? !!req.result : req.result?.rev !== job.rev)) { heads.transaction.abort(); return }
      // 列表中的数量只给出友好提示。并行添加不同任务时须在同一写事务内再检查容量，超额则回滚两张表。
      if (raw) {
        const count = heads.count(IDBKeyRange.bound(owner.scope+'/',owner.scope+'/~'))
        count.onsuccess = () => { if (count.result >= 12) heads.transaction.abort() }
      }
      if (remove) heads.delete(key)
      else heads.put({ rev:next.rev, expires:job.created+duration, data },key)
      if (ended || remove) inputs.delete(key)
      else if (raw) inputs.add(raw,key)
    }
  })
  return next
}

/** enqueue 接收本机身份和经用户确认的输入，按协议版本与完整输入去重，返回新任务。相同任务未清理时拒绝重复创建。 */
export async function enqueue(owner: StudyIdentity, input: JobInput) {
  const bytes = new TextEncoder().encode(JSON.stringify(['practice.preview.v1',owner.scope,input]))
  const hash = await crypto.subtle.digest('SHA-256',bytes)
  const id = Array.from(new Uint8Array(hash), n => n.toString(16).padStart(2,'0')).join('')
  const list = await listJobs(owner)
  if (list.some(job => job.id === id)) throw new Error('相同输入已有任务，请核对或清理后重新创建')
  if (list.length >= 12) throw new Error('本机最多保留 12 项，请清理已结束的任务')
  return saveJob(owner,{ id, kind:input.kind, state:'queued', total:units(input), done:0, created:Date.now(), rev:'', marks:[], priority:false }, input)
}
