/** 分段进度是已保存的项目修订与验收证据的派生视图，不单独同步。不同模式分别核算，旧验收仍供复盘。 */
import type { CacheWork, History, Revision } from './labModel'

/** cacheProgress 接收当前模式 mode 和可选历史 history，返回各阶段未被覆盖的分支、当前通过阶段及最近的历史验收。
 * 服务端已检查父版本序号严格递减。按序号逆序扫描，用八位标记把已出现的阶段传播到父节点。
 * 即使两次同阶段保存之间切换了模式或练习其他阶段，也能识别旧版本。并发分支之间不按时钟猜测先后。
 * 缺失父版本时仅供查阅，不能确认当前成绩。纯计算无网络错误，不修改输入。
 */
export function cacheProgress(mode: CacheWork['mode'], history?: History) {
  const accepted = new Set(history?.accepted)
  const latest = new Map<number, Revision[]>()
  const previous = new Map<number, Revision>()
  const descendants = new Map<string, number>()
  const done = new Set<number>()
  const rows = [...(history?.rows ?? [])].sort((a, b) => b.seq - a.seq || b.at - a.at || b.id.localeCompare(a.id))
  for (const row of rows) {
    let mask = descendants.get(row.id) ?? 0
    if (row.work?.mode === mode) {
      const stage = row.work.stage
      const bit = 1 << (stage - 1)
      if (!(mask & bit)) {
        const branches = latest.get(stage) ?? []
        branches.push(row)
        latest.set(stage, branches)
      }
      if (accepted.has(row.id) && !previous.has(stage)) previous.set(stage, row)
      mask |= bit
    }
    for (const parent of row.parents ?? []) descendants.set(parent, (descendants.get(parent) ?? 0) | mask)
  }
  if (!history?.missing) {
    for (const [stage, branches] of latest) {
      if (branches.length === 1 && accepted.has(branches[0].id)) done.add(stage)
    }
  }
  return { accepted, latest, previous, done }
}
