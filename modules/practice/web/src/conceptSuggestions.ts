/** 知识图谱只按本机可见的术语提出候选，不使用来源原文或模型。候选需要人工核对，不能改变证据、关系或学习进度。 */
import type { Relation } from './KnowledgeRelations'

/** 固定词表只收录明确的术语对。实现名保留命名空间，避免将具体库类型当成通用概念。 */
const pairs = [
  ['互斥锁', 'mutex', 'mutual exclusion lock'], ['读写锁', 'rwlock', 'read-write lock'],
  ['信号量', 'semaphore'], ['动态规划', 'dynamic programming'], ['二分查找', 'binary search'],
  ['滑动窗口', 'sliding window'], ['深度优先搜索', 'depth-first search', 'dfs'],
  ['广度优先搜索', 'breadth-first search', 'bfs'], ['链表', 'linked list'],
  ['哈希表', '散列表', 'hash table'], ['栈', 'stack'], ['队列', 'queue'],
  ['垃圾回收', 'garbage collection'], ['依赖注入', 'dependency injection'],
  ['单元测试', 'unit testing'], ['事务隔离', 'transaction isolation'],
]
const implementations = new Map([
  ['sync.mutex', '互斥锁'], ['go sync.mutex', '互斥锁'], ['std::mutex', '互斥锁'],
  ['sync.rwmutex', '读写锁'], ['go sync.rwmutex', '读写锁'], ['std::stack', '栈'], ['std::queue', '队列'],
])
type Suggestion = { from: string; to: string; kind: 'synonym' | 'implementation'; reason: string }

/** term 接收知识点名称 string，返回规范名称与可选术语组。仅规整全半角、大小写和空白，不按子串推断关系，无异常。 */
function term(name: string) {
  const text = name.normalize('NFKC').trim().toLowerCase().replace(/\s+/g, ' ')
  return { text, group: pairs.find(row => row.includes(text))?.[0] }
}

/** suggestRelations 接收选中编号 string、可用知识字典 Map、历史 Relation[] 和重定向 Map。
 * 返回至多八条 Suggestion。已有记录包括已删除的主张一律不再提示，缺少有效端点返回空，无外部调用。
 */
export function suggestRelations(current: string, points: Map<string, { names: string[] }>, rows: Relation[], redirects: Map<string, string>): Suggestion[] {
  const source = points.get(current)?.names
  if (!source?.length) return []
  const seen = new Set([current])
  for (const row of rows) for (const { value } of row.history) {
    if (value.from === current) seen.add(value.to)
    if (value.to === current) seen.add(value.from)
  }
  const choices: Suggestion[] = []
  const left = source.map(term)
  for (const [id, point] of points) {
    if (seen.has(id) || redirects.has(id)) continue
    const right = point.names.map(term)
    // 先核对明确的类型归属。具体实现始终指向抽象概念，防止用户从另一端打开时方向反转。
    if (left.some(a => right.some(b => b.group && implementations.get(a.text) === b.group))) {
      choices.push({ from: current, to: id, kind: 'implementation', reason: '具体类型与通用术语匹配' })
    } else if (right.some(b => left.some(a => a.group && implementations.get(b.text) === a.group))) {
      choices.push({ from: id, to: current, kind: 'implementation', reason: '具体类型与通用术语匹配' })
    } else if (left.some(a => right.some(b => a.group && a.group === b.group && a.text !== b.text))) {
      choices.push({ from: current, to: id, kind: 'synonym', reason: '命中本机中英文与别名词表' })
    } else if (left.some(a => right.some(b => a.text && a.text === b.text))) {
      choices.push({ from: current, to: id, kind: 'synonym', reason: '名称相同，请核对语境和版本' })
    }
    if (choices.length === 8) break
  }
  return choices
}
