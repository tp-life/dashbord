/** 后台任务只准备候选，正式写入仍由原表单执行。各处理器均为只读，重启后只补未完成的检查点。
 * 仓库查询只保留相对定位，不保存源码、调用结果或私人笔记。资料按版本引用，卡包由用户明确授权后临时加密。
 */
import { api } from './runtime'
import { newID } from './shared'
import { locationOf, type Item, type Shelf } from './materials'
import { inspect, type Analysis, type Step } from './researchModel'
import type { PolicyPreview, ReviewPolicy } from './api'
import type { CardFile, CardPreview } from './CardExchange'
import type { Attachment, Goal } from './GoalsView'

export const titles = { trace: '仓库分析', route: '路线生成', links: '批量关联', cards: '卡包导入', policy: '排期重算' }
export type Kind = keyof typeof titles
export type JobInput =
  | { kind: 'trace'; repo: string; base: string; head: string; steps: Pick<Step, 'file' | 'symbol'>[] }
  | { kind: 'route' | 'links'; refs: Pick<Item, 'material' | 'heads'>[] }
  | { kind: 'cards'; deck_id: string; format: CardFile; text: string; mapping?: { front: number; back: number; tags: number } }
  | { kind: 'policy'; target: ReviewPolicy; head: string }
export type Proposal =
  | { kind: 'trace'; data: Analysis; input: Extract<JobInput,{ kind:'trace' }> }
  | { kind: 'cards'; data: CardPreview; input: Extract<JobInput,{ kind:'cards' }> }
  | { kind: 'policy'; data: PolicyPreview }
  | { kind: 'route' | 'links'; goal: Goal; refs: Attachment[] }

export type Checkpoint = {
  id: string; kind: Kind; rev: string; created: number; priority: boolean
  state: 'queued' | 'running' | 'paused' | 'failed' | 'ready' | 'stale' | 'done' | 'cancelled'
  done: number; total: number; marks: string[]; summary?: string; reason?: string
}

/** materialGoal 接收已核对的资料数组 items 和稳定步骤号 ids，返回独立目标及逐项关联草案。空选择由入口拦截。
 * 关联目标的实际事务会再次比对全部父版本，重排、删步或撤销时仍沿用目标编辑器的原规则。
 */
export function materialGoal(items: Item[], ids = items.map(() => newID())) {
  const subjects = new Set(items.map(item => item.value.subject).filter(Boolean))
  const nodes = items.map(({ value }, i) => ({
    id: ids[i], title: value.title, minutes: 15, requires: [], concept: '',
    source: [value.title, locationOf(value.source)].filter(Boolean).join(' · '),
  }))
  const refs = items.map((item, i) => ({ material: item.material, heads: item.heads, node: nodes[i].id }))
  const goal: Goal = { title: '资料研习 · ' + Array.from(nodes[0].title).slice(0, 100).join(''),
    subject: subjects.size === 1 ? [...subjects][0] : subjects.size ? '跨学科研习' : '自主学习',
    nodes, status: 'active', assessment: '', minutes: 25, accepted: [], deadline: '', template: '',
    criteria: '独立解释资料的要点，并用一个新例子验证' }
  return { goal, refs }
}

/** units 接收已选任务 input，返回可独立恢复的处理单元数。卡包查重和策略比较依赖整份快照，禁止拆开后各自确认。 */
export function units(input: JobInput) {
  if (input.kind === 'trace') return input.steps.length
  if ('refs' in input) return input.refs.length
  return 1
}

/** Changed 表示授权范围内的输入已变化。此时只允许用户新建任务，不能自动把旧许可用于新内容。 */
export class Changed extends Error {}

/** checkedMaterials 接收任务输入、身份 scope 和取消信号 signal，返回顺序与原选择一致的当前条目。缺项、换版和撤回均拒绝。 */
async function checkedMaterials(input: Extract<JobInput,{ refs: unknown }>, scope: string, signal: AbortSignal) {
  const shelf = await api<Shelf>('/api/practice/materials', { signal, cache:'no-store', headers:{ 'X-Practice-Scope':scope } })
  const byId = new Map(shelf.items.map(item => [item.material,item]))
  return input.refs.map(ref => {
    const item = byId.get(ref.material)
    if (item?.status !== 'active' || JSON.stringify(item.heads) !== JSON.stringify(ref.heads)) throw new Changed()
    return item
  })
}

/** preview 接收输入、当前身份、取消信号和已确认的分片凭据 marks，返回整组候选。只访问学习模块的受保护预检接口，错误交给队列暂停处理。 */
export async function preview(input: JobInput, scope: string, signal: AbortSignal, marks: string[]): Promise<Proposal> {
  const options = { method:'POST', headers:{ 'X-Practice-Scope':scope }, signal, timeoutMs:30000 }
  switch (input.kind) {
    case 'trace': {
      const data = await inspect(scope, input, signal)
      if (data.head !== input.head || data.steps?.length !== input.steps.length ||
        data.steps.some((point,i) => String(point.line) !== marks[i])) throw new Changed()
      return { kind:input.kind, data, input }
    }
    case 'policy': {
      const data = await api<PolicyPreview>('/api/practice/review-policy/preview', {
        ...options, body:JSON.stringify({ target:input.target }),
      })
      if (data.head.id !== input.head || marks.length && data.token !== marks[0]) throw new Changed()
      return { kind:input.kind, data }
    }
    case 'cards': {
      const { format, deck_id, text, mapping } = input
      const data = await api<CardPreview>('/api/practice/cards/exchange', {
        ...options, body:JSON.stringify({ action:'preview', format, deck_id, text, mapping }),
      })
      if (!data.preview || marks.length && data.preview.digest !== marks[0]) throw new Changed()
      return { kind:input.kind, data, input }
    }
    default: {
      const items = await checkedMaterials(input, scope, signal)
      const { goal, refs } = materialGoal(items, marks)
      return { kind:input.kind, goal, refs:input.kind === 'links' ? refs : [] }
    }
  }
}

/** advance 接收上次检查点 job、加密输入解封后的 input、身份与取消信号，返回下个进度。只在整片完成后推进。
 * 逐函数检查绑定固定提交。资料每 20 份确定一次稳定步骤编号。拿取候选时仍重查整组，避免部分更新混在同一份结果。
 */
export async function advance(job: Checkpoint, input: JobInput, scope: string, signal: AbortSignal): Promise<Checkpoint> {
  const marks = [...job.marks]
  let summary = ''
  if (input.kind === 'trace') {
    const part = await inspect(scope, { ...input, steps:[input.steps[job.done]] }, signal)
    if (part.head !== input.head || !part.steps?.[0]) throw new Changed()
    marks.push(String(part.steps[0].line))
    summary = '已定位 ' + marks.length + ' 个函数，打开时复核整个调用路径'
  } else if ('refs' in input) {
    const items = await checkedMaterials(input, scope, signal)
    const end = Math.min(job.done + 20,items.length)
    while (marks.length < end) marks.push(newID())
    const prepared = materialGoal(items.slice(0,marks.length),marks)
    summary = '已生成 ' + prepared.goal.nodes.length + ' 步' + (input.kind === 'links' ? '，逐项关联资料' : '，仅复制标题与定位')
  } else {
    const proposal = await preview(input, scope, signal, [])
    if (proposal.kind === 'cards' && proposal.data.preview) {
      marks.push(proposal.data.preview.digest)
      const rows = proposal.data.preview.rows
      summary = '共 ' + rows.length + ' 条，新增 ' + rows.filter(row => row.status === 'new').length + ' 条'
    } else if (proposal.kind === 'policy') {
      marks.push(proposal.data.token)
      summary = '已重算 ' + proposal.data.units + ' 个复习单元，比较未来 90 天'
    } else throw new Changed()
  }
  return { ...job, marks, summary, done:marks.length, state:marks.length === job.total ? 'ready' : 'queued' }
}
