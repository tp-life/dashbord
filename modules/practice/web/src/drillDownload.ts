/** 专项训练下载属于本机可再生副本，不进入同步或备份。加密保存已确认的进度，待交操作独立持久化，断网重开按父版本重放。 */
import type { Question } from './ExerciseFields'
import type { DrillTicket } from './drillOutbox'
import type { StudyIdentity } from './studyWorkspace'
import { seal, unseal } from './localCopy'

type Face = Pick<Question, 'id' | 'version' | 'subject' | 'kind' | 'prompt' | 'options'>
export type DrillPaper = { session: string; head: string; title: string; position: number; total: number; questions: Face[]
  answer: string; raw?: string; unsure?: boolean }
export type DrillRange = { session: string; head: string; position: number; total: number; question: string }

/** 旧单题副本缺少范围字段。新下载只在同一工作区保留一份，从首题开始按原顺序消耗。 */
export type DrillCopy = {
  session: string; head: string; title: string; question: Face; answer: string; raw?: string; unsure?: boolean
  paper?: string; position?: number; total?: number; next?: Face[]
}

/** drillName 接收工作区标识，返回独立于待交箱的下载键，无副作用或错误。 */
export function drillName(scope: string) {
  return 'practice.question.v1.' + scope
}

/** face 接收题目投影，返回可落盘的最小字段。缺失题面或版本时拒绝替换旧下载，不透传答案、提示或来源。 */
function face(q: Face): Face {
  if (!q?.id || !q.prompt || !q.version) throw new Error('题面副本异常')
  const { id, version, subject, kind, prompt, options } = q
  return { id, version, subject, kind, prompt, options }
}

/** paperCopy 接收派发结果、原页面范围和所选题数，返回校验过的本机首题和后续队列。版本错配或题目缺失时抛错。 */
export function paperCopy(paper: DrillPaper, range: DrillRange, count: number): DrillCopy {
  const { session, head, position, title, total, questions, answer, raw, unsure } = paper
  if (range.head !== head || range.session !== session || position !== range.position || total !== range.total ||
    questions?.length !== count || count < 1 || position + count - 1 > total || questions[0]?.id !== range.question ||
    new Set(questions.map(q => q.id)).size !== count) throw new Error('试卷与当前进度不符，请重新选择下载范围。')
  return { session, head, position, total, paper: title, title: title + ' · 第 ' + position + ' 题',
    question: face(questions[0]), next: questions.slice(1).map(face), answer, raw, unsure }
}

/** loadQuestion 接收已验证的身份，异步返回本机副本或空值。密文异常保留原件，不能退回使用工作区外的其他副本。 */
export async function loadQuestion(owner: StudyIdentity) {
  const name = drillName(owner.scope)
  const value = localStorage.getItem(name)
  if (!value) return
  const copy = await unseal<DrillCopy>(owner.key, name, value)
  if (!copy.head || !copy.session) throw new Error('题面副本异常')
  face(copy.question)
  if (copy.next?.length) {
    if (!copy.paper || !copy.position || !copy.total || copy.position + copy.next.length > copy.total) throw new Error('试卷范围异常')
    copy.next.forEach(face)
  }
  return copy
}

/** saveQuestion 接收身份、当前试卷、原始密文、有效性检查和可选空间上限。异步加密并有条件替换，容量或并发错误保留旧下载。 */
export async function saveQuestion(owner: StudyIdentity, copy: DrillCopy, before: string | null, active: () => boolean, limit = 2048) {
  const name = drillName(owner.scope)
  const { session, head, title, answer, raw, unsure, paper, position, total } = copy
  const value = await seal(owner.key, name, { session, head, title, answer, raw, unsure, paper, position, total,
    question: face(copy.question), next: copy.next?.map(face) })
  if (value.length * 2 > limit * 1024) throw new Error('加密后约 ' + Math.ceil(value.length / 512) + ' KiB，超过上限，请减少题数或调大上限。')
  if (!active() || localStorage.getItem(name) !== before) throw new Error('本机题面或身份已变化，请重新核对。')
  localStorage.setItem(name, value)
}

/** step 接收一份已核对父项的题面和本机操作，返回后继副本。暂停、披露或范围耗尽时结束，不推断成绩，不复用上一题回答。 */
function step(copy: DrillCopy, ticket: DrillTicket): DrillCopy | undefined {
  const { action, id, answer, raw, unsure } = ticket.command
  if (action === 'draft') return { ...copy, head: id, answer, raw, unsure }
  if (action !== 'submit' || !copy.next?.length || !copy.position || !copy.paper) return
  const position = copy.position + 1
  return { ...copy, head: id, position, title: copy.paper + ' · 第 ' + position + ' 题',
    question: copy.next[0], next: copy.next.slice(1), answer: '', raw: '', unsure: false }
}

/** projectPaper 接收已确认的下载和待交操作，返回当前题面或结束原因。只沿相同会话、父版本和题号推进，遇分叉立即停下核对。 */
export function projectPaper(base: DrillCopy, tickets: DrillTicket[]) {
  const byParent = new Map<string, DrillTicket[]>()
  for (const t of tickets) {
    if (t.session !== base.session) continue
    const siblings = byParent.get(t.command.base) || []
    siblings.push(t)
    byParent.set(t.command.base, siblings)
  }
  let current: DrillCopy | undefined = base
  const applied: string[] = []
  while (current) {
    const children: DrillTicket[] = byParent.get(current.head) || []
    if (!children.length) return { current, applied }
    const ticket = children[0]
    if (children.length !== 1 || ticket.rejected || ticket.question !== current.question.id || applied.length >= tickets.length) {
      return { applied, message: '本批存在冲突，原稿已保留，请联网核对。' }
    }
    applied.push(ticket.command.id)
    const finished = ticket.command.action === 'submit' && !current.next?.length
    current = step(current, ticket)
    if (finished) return { applied, message: '本题操作等待确认。本批作答已保存，联网后可查看反馈。' }
  }
  return { applied, message: '本题操作等待确认，联网后可查看反馈。' }
}

/** advanceQuestion 接收已确认操作及设备身份，异步推进下载的原分支。写入失败交给待交箱保留原操作，防止断网后重开旧题。 */
export async function advanceQuestion(owner: StudyIdentity, ticket: DrillTicket) {
  const name = drillName(owner.scope)
  /** apply 无参数，跨标签加锁后重新读取，父版本不符说明已确认或已换题。存储失败由调用页提示。 */
  async function apply() {
    const before = localStorage.getItem(name)
    if (!before) return
    const copy = await loadQuestion(owner)
    if (!copy || copy.head !== ticket.command.base || copy.session !== ticket.session || copy.question.id !== ticket.question) return
    const next = step(copy, ticket)
    if (next) await saveQuestion(owner, next, before, () => true)
    else if (localStorage.getItem(name) === before) localStorage.removeItem(name)
  }
  return navigator.locks ? navigator.locks.request(name, apply) : apply()
}
