/** 学习日的本机缓存。仅保留一个规划日的可重建副本。范围和容量属于此副本的设备元数据，随规划日失效，不跨端同步或备份。 */
import { seal, unseal } from './localCopy'
import type { Session, StudyData, Task } from './study'
import type { StudyIdentity } from './studyWorkspace'

/** goals 缺省表示包含所有任务，空列表表示当天停止缓存。无目标的自由学习任务归在空字符串下。 */
export type DayRange = { goals?: string[]; limit: number }
export type DayCopy = Pick<StudyData, 'end' | 'now'> & {
  offset: number
  range?: DayRange
  agenda: Pick<StudyData['agenda'], 'day' | 'version' | 'done' | 'merged' | 'sessions'> & { items: Task[] }
}

/** dayKey 接收当前身份，返回最近采纳日的本机键。独立于停点队列，清理时不会触及未提交内容。 */
export function dayKey(owner: StudyIdentity) {
  return 'practice.day.v1.' + owner.scope
}

/** occupied 接收存储键和加密内容，按每字符两字节估算占用，向上取整返回 KiB。实际可用配额由浏览器决定。 */
export function occupied(name: string, value: string) {
  return Math.ceil((name.length + value.length) * 2 / 1024)
}

/** select 接收服务端投影、校时差、缓存范围与可选新会话，返回最少字段。筛选先于序列化，避免未选目标的笔记或完成标志留在磁盘。 */
function select(data: StudyData, offset: number, range: DayRange, started?: Session): DayCopy {
  const { day, version, done, merged, sessions, plan } = data.agenda
  /** includes 接收任务快照，返回能否纳入本次下载。缺少目标号的旧任务按自由学习处理。 */
  function includes(task: Task) {
    return !range.goals || range.goals.includes(task.goal ?? '')
  }
  const items = (plan?.items ?? []).filter(includes)
  const open = sessions.filter(s => !s.done && !done[s.task.id] && s.id !== started?.id && includes(s.task))
  if (started && includes(started.task)) open.unshift(started)
  const completed: Record<string, boolean> = {}
  for (const task of items) if (done[task.id]) completed[task.id] = true
  return { end: data.end, now: started?.started ?? data.now, offset, range, agenda: {
    day, version: items.length ? version : '', done: completed, merged: merged && !!(items.length || open.length), items,
    // 版本号仅供在线核对。历史定位与历史笔记不扩充已授权的下载范围，离线保留最后位置及本机待交事件。
    sessions: open.map(s => ({ ...s, notes: undefined, resume_version: undefined, previous_bookmarks: undefined })),
  } }
}

/** storeDay 接收原身份、日投影、校时差、可选刚开始的会话和用户选择、有效性检查函数。返回落盘结果或过期空值。
 * 在浏览器锁内重读范围，后台刷新不能恢复用户刚清除的内容。单键原子替换失败保留旧密文，超出预算、密文损坏和权限问题交给页面提示。
 */
export async function storeDay(owner: StudyIdentity, data: StudyData, offset: number, started: Session | undefined,
  selected: DayRange | undefined, current: () => boolean) {
  const name = dayKey(owner)
  /** write 无参数，锁内重核原版本并加密替换，返回新副本和占用。旧浏览器写前再次比较原文，冲突则留待下一次刷新。 */
  async function write() {
    if (!current()) return
    const before = localStorage.getItem(name)
    let range = selected
    // 手动重建或清理时允许替换损坏的计划副本，自动刷新不能悄悄丢掉原下载范围。
    if (!range && before) {
      const old = await unseal<DayCopy>(owner.key, name, before)
      if (old.agenda.day.date === data.agenda.day.date && old.agenda.day.zone === data.agenda.day.zone) range = old.range
    }
    range ??= { limit: 1024 }
    const copy = select(data, offset, range, started)
    const value = await seal(owner.key, name, copy)
    const size = occupied(name, value)
    if (!current()) return
    if (localStorage.getItem(name) !== before) throw new Error('另一页已更新计划，请重新核对。')
    if (size > range.limit) throw new Error('本次下载约需 ' + size + ' KiB，超过上限。请缩小范围或调整容量。')
    // 清理后仅留下当日停用标记，直至手动恢复或进入下一规划日。没有任何计划的初次访问无需占用存储。
    if (!copy.agenda.items.length && !copy.agenda.sessions.length && !range.goals) {
      localStorage.removeItem(name)
      return { copy, size: 0 }
    }
    localStorage.setItem(name, value)
    return { copy, size }
  }
  return navigator.locks ? navigator.locks.request(name, write) : write()
}
