/** 项目计划草稿只保留在本浏览器。每条密文独立存储，其他标签页完成不同操作时不会覆盖整份待办列表。 */
import type { TaskPosition } from './taskPosition'
import type { HubProject, Iteration, IterationInput, Requirement, RequirementInput, Milestone, MilestoneInput, ProjectMeta, Task, TaskInput, TaskWork } from './api'

export type DraftAccess = { scope: string; key: CryptoKey }
type DraftIdentity = {
  scope: string
  project_id: string
  operation_id: string
  expected_updated_at: string | null
}
// 沿用已有密文格式，以顶层目标字段区分草稿。新建也必须保留空目标，防止丢失编辑目标后误判为新建。
export type TaskDraft = DraftIdentity & {
  task_id: string
  milestone_operation_id?: string
  input: TaskInput
}
export type MilestoneDraft = DraftIdentity & {
  milestone_id: string
  input: MilestoneInput
}
// 位置草稿只携带拖动时的版本和锚点。卡片标题和编号只供本机核对，不进入宿主写入协议。
export type PositionDraft = Omit<DraftIdentity, 'expected_updated_at'> & {
  position: TaskPosition
  input: { title: string; number: number; anchor_number?: number; from_name?: string; to_name?: string }
}
export type PositionReply = { scope: string; operation_id: string; project_id: string; task_id: string; changed: number }
// 资料草稿只能保存用户明确修改的字段。表单快照、项目配置、账号对象和笔记内容不进入浏览器存储。
const profileFields = ['name', 'description', 'default_branch', 'git_account_id', 'note_id', 'pinned', 'tags', 'links'] as const
export type ProjectPatch = Pick<ProjectMeta, typeof profileFields[number]>
export type ProjectDraft = DraftIdentity & { expected_updated_at: string; patch: ProjectPatch; input: { title: string } }
export type ProjectReply = {
  scope: string; operation_id: string; project_id: string; updated_at: string; patch: ProjectPatch; modified: boolean
}
/** 本机需求草稿仅包含可编辑文本、任务标识和原版本，不保存引用的任务正文。 */
export type RequirementDraft = DraftIdentity & { requirement_id: string; input: RequirementInput }
/** 草稿只容纳周期表单。结束和结转必须重新读取在线预览，禁止排队执行。 */
export type IterationDraft = DraftIdentity & { iteration_id: string; input: IterationInput }
export type PlanDraft = IterationDraft | RequirementDraft | TaskDraft | MilestoneDraft | PositionDraft | ProjectDraft
export type DraftEntry = { draft: PlanDraft; savedAt: number; sealed: string }
export const draftPrefix = 'dashbord.projects.task-drafts.v1.'
const encoder = new TextEncoder()

/** 接收 bytes（字节数组），返回适合浏览器本地存储的文本。分段处理较长任务说明，不会超过函数参数限制。 */
function encode(bytes: Uint8Array): string {
  let raw = ''
  for (let i = 0; i < bytes.length; i += 8192) raw += String.fromCharCode(...bytes.subarray(i, i + 8192))
  return btoa(raw)
}

/** 接收 value（标准 Base64 文本），返回新字节数组，格式损坏抛出浏览器解码异常。 */
function decode(value: string) {
  return Uint8Array.from(atob(value), c => c.charCodeAt(0))
}

/** 接收已鉴权响应中的 scope（用户与库的范围）和 key（专用密钥），返回不可导出的页面内密钥或协议错误。 */
export async function draftAccess({ scope, key }: { scope: string; key: string }): Promise<DraftAccess> {
  const bytes = decode(key)
  if (!/^[a-f0-9]{64}$/.test(scope) || bytes.length !== 32) throw new Error('本机草稿身份无效')
  return { scope, key: await crypto.subtle.importKey('raw', bytes, 'AES-GCM', false, ['encrypt', 'decrypt']) }
}

/** 以 scope、operation（授权范围与操作 UUID）构建唯一键。项目和任务身份只存在于加密正文中。 */
function storageKey(scope: string, operation: string): string {
  return draftPrefix + scope + '.' + operation
}

/** 接收 access（页面密钥）、name（存储键）及 sealed（密文）。返回草稿快照，篡改、错位或格式损坏时拒绝。 */
async function open(access: DraftAccess, name: string, sealed: string): Promise<DraftEntry> {
  const bytes = decode(sealed)
  const raw = await crypto.subtle.decrypt({
    name: 'AES-GCM', iv: bytes.slice(0, 12), additionalData: encoder.encode(name),
  }, access.key, bytes.slice(12))
  const { draft, savedAt } = JSON.parse(new TextDecoder().decode(raw))
  const isTask = typeof draft?.task_id === 'string'
  const isIteration = typeof draft?.iteration_id === 'string'
  const isRequirement = typeof draft?.requirement_id === 'string'
  const isMilestone = typeof draft?.milestone_id === 'string'
  const move = draft?.position
  const isMove = move != null
  const isProject = draft?.patch != null
  const target = isProject ? draft.project_id : isTask ? draft.task_id : isIteration ? draft.iteration_id : isRequirement ? draft.requirement_id : draft?.milestone_id
  // 任务只能引用现有记录或新建操作中的一种。里程碑本身没有父节点，因而不会出现循环等待。
  if (Number(isIteration) + Number(isRequirement) + Number(isTask) + Number(isMilestone) + Number(isMove) + Number(isProject) !== 1 ||
      (isIteration && (!['week', 'fortnight', 'month', 'custom'].includes(draft.input?.cadence) ||
        typeof draft.input?.start !== 'string' || typeof draft.input?.end !== 'string')) ||
      (isRequirement && (!Array.isArray(draft.input?.task_ids) || draft.input.task_ids.some((id: unknown) => typeof id !== 'string' || !id) ||
        ['background', 'proposal', 'criteria', 'conclusion'].some(key => typeof draft.input[key] !== 'string'))) ||
      (isProject && (!validProjectPatch(draft.patch) || typeof draft.expected_updated_at !== 'string')) ||
      (isMove && (!move.id || !move.updated_at || !Number.isInteger(draft.input?.number) ||
        !!move.anchor_id !== !!move.anchor_version || move.id === move.anchor_id ||
        !['todo', 'doing', 'done'].includes(move.from) || !['todo', 'doing', 'done'].includes(move.to))) ||
      (draft.milestone_operation_id != null &&
      (!isTask || typeof draft.milestone_operation_id !== 'string' || !draft.milestone_operation_id ||
       draft.milestone_operation_id === draft.operation_id || draft.input?.milestone_id)) ||
      !Number.isFinite(savedAt) || draft?.scope !== access.scope || !draft.project_id || !draft.input?.title ||
      storageKey(access.scope, draft.operation_id) !== name || !!target !== !!draft.expected_updated_at) {
    throw new Error('无法核对原计划或操作号')
  }
  return { draft, savedAt, sealed }
}

/** 接收 access（页面身份）和 storage（当前浏览器存储），返回先列出新建里程碑、同组按时间排列的草稿及损坏数量。存储不可读时抛错。 */
export async function readTaskDrafts(access: DraftAccess, storage: Storage) {
  const prefix = storageKey(access.scope, '')
  const entries: DraftEntry[] = []
  let unreadable = 0
  // 首先固定键名清单，再逐项解密。异步等待期间其他标签页增删记录，由下一次存储通知重新读取。
  const keys: string[] = []
  for (let i = 0; i < storage.length; i++) {
    const key = storage.key(i)
    if (key?.startsWith(prefix)) keys.push(key)
  }
  for (const key of keys) {
    const sealed = storage.getItem(key)
    if (sealed == null) continue
    try { entries.push(await open(access, key, sealed)) } catch { unreadable++ }
  }
  entries.sort((a, b) => Number(isNewMilestone(b.draft)) - Number(isNewMilestone(a.draft)) || a.savedAt - b.savedAt)
  return { entries, unreadable }
}

/** 接收 access（内存密钥）、draft（已固定时间与目标的计划）和 storage（本机存储），返回写入快照或存储错误。
 * 未收到回执前不允许复用同一操作号替换正文，否则旧请求可能已成功，用户却看到另一份待发内容。
 */
export async function persistTaskDraft(access: DraftAccess, draft: PlanDraft, storage: Storage): Promise<DraftEntry> {
  if (draft.scope !== access.scope) throw new Error('草稿工作区已变化')
  const name = storageKey(access.scope, draft.operation_id)
  const savedAt = Date.now()
  const iv = crypto.getRandomValues(new Uint8Array(12))
  const data = await crypto.subtle.encrypt({
    name: 'AES-GCM', iv, additionalData: encoder.encode(name),
  }, access.key, encoder.encode(JSON.stringify({ draft, savedAt })))
  const bytes = new Uint8Array(iv.length + data.byteLength)
  bytes.set(iv)
  bytes.set(new Uint8Array(data), iv.length)
  const sealed = encode(bytes)
  const previous = storage.getItem(name)
  if (previous != null) {
    const old = await open(access, name, previous)
    if (JSON.stringify(old.draft) !== JSON.stringify(draft)) throw new Error('上次提交尚未确认，请先核对项目草稿')
    return old
  }
  storage.setItem(name, sealed)
  return { draft, savedAt, sealed }
}

/** 接收 entry（当时显示或提交的快照）、storage（浏览器存储），返回原记录是否仍在。无法读取时抛错。 */
export function hasTaskDraft(entry: DraftEntry, storage: Storage): boolean {
  return storage.getItem(storageKey(entry.draft.scope, entry.draft.operation_id)) === entry.sealed
}

/** 接收 entry（明确放弃或收到回执的快照）、storage（浏览器存储），无返回值。删除失败由调用方提示再次核对。 */
export function forgetTaskDraft(entry: DraftEntry, storage: Storage) {
  if (hasTaskDraft(entry, storage)) storage.removeItem(storageKey(entry.draft.scope, entry.draft.operation_id))
}

/** 接收 expected（用户提交的工作明细）、saved（任务回执明细）、edit（可选的依赖编辑）和 development（可选的研发选择），返回可见内容是否一致，无异常。
 * 旧调用方没有发送明细时视为保留。忽略服务端分配的版本以及删除标记，避免将已删除项作为待提交输入。 */
export function workMatches(expected?: TaskWork, saved?: TaskWork, edit?: TaskInput['dependency_edit'], development?: string[]): boolean {
  // 逐项核对确认的研发引用。历史移除项不属于用户选择，旧表单省略整个集合时不要求清空。
  if (development !== undefined) {
    const active = Object.values(saved?.development ?? {}).filter(row => row.version % 2 === 1).map(row => row.value).sort()
    if (JSON.stringify(active) !== JSON.stringify([...development].sort())) return false
  }
  // 奇数版本才是当前关系，按标识核对以免经过排序或合并后误判。原因只在实际受阻时才会生成历史。
  if (edit) {
    const active = Object.keys(saved?.dependencies ?? {}).filter(id => (saved?.dependencies?.[id] ?? 0) % 2 === 1).sort()
    if (edit.blocked !== !!saved?.blocked || edit.waiting !== !!saved?.waiting ||
      JSON.stringify(active) !== JSON.stringify([...edit.task_ids].sort())) return false
  }
  if (!expected) return true
  // 按名称集合核对标签，避免平台排序与浏览器顺序不同导致误报，旧草稿缺省时不清空。
  if (expected.issue_labels && JSON.stringify([...expected.issue_labels].sort()) !== JSON.stringify([...(saved?.issue_labels ?? [])].sort())) return false
  // 旧草稿省略排程约束时不要求清空，显式清除和新时刻均按真实时间核对。
  if (expected.timing && ((expected.timing.minutes ?? 0) !== (saved?.timing?.minutes ?? 0) ||
      (expected.timing.earliest ? Date.parse(expected.timing.earliest) : null) !==
      (saved?.timing?.earliest ? Date.parse(saved.timing.earliest) : null))) return false
  /** 接收 work（可选工作明细），返回按稳定标识排列的可编辑值，无外部操作和异常。 */
  function comparable(work?: TaskWork) {
    const items = Object.entries(work?.checklist ?? {}).filter(([, item]) => !item.deleted)
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([id, item]) => [id, item.text?.trim() ?? '', !!item.done, item.position ?? 0])
    return JSON.stringify([work?.parent_task_id || '', work?.estimate || 0, work?.acceptance || '', items])
  }
  return comparable(expected) === comparable(saved)
}

/** 接收 input（任务或里程碑输入）与 saved（对应记录），返回提交字段是否一致。省略字段兼容旧草稿，
 * 清空日期必须生效。按同一时刻比较时间，时区表示不同不影响结果，无异常。 */
function matchesPlanFields(input: TaskInput | MilestoneInput, saved: Task | Milestone): boolean {
  if (input.title !== undefined && saved.title !== input.title.trim()) return false
  if (input.description !== undefined && saved.description !== input.description) return false
  if (input.due_at !== undefined && (input.due_at === null ? saved.due_at != null :
      !saved.due_at || Date.parse(input.due_at) !== Date.parse(saved.due_at))) return false
  // 任务清空截止日期后宿主会移除提醒，里程碑保留原提醒设置。
  const minutes = 'status' in saved && input.due_at === null ? -1 : input.remind_minutes
  return input.remind_minutes === undefined || saved.remind_minutes === minutes
}

/** 接收 draft（需求草稿）和 reply（宿主响应），返回已核实的需求。正文或关联不一致抛错保留原稿。
 * 奇数表示已关联，偶数是历史解除记录。顺序可变，不能只比对关联数量。 */
export function confirmedRequirement(draft: RequirementDraft, reply: { scope: string; operation_id: string; requirement: Requirement }): Requirement {
  const row = reply?.requirement
  const input = draft.input
  if (!row?.id || !row.updated_at || reply.scope !== draft.scope || reply.operation_id !== draft.operation_id ||
      row.project_id !== draft.project_id || (draft.requirement_id && row.id !== draft.requirement_id) ||
      row.title !== input.title.trim() || row.background !== input.background || row.proposal !== input.proposal ||
      row.criteria !== input.criteria || row.conclusion !== input.conclusion ||
      !row.task_links || typeof row.task_links !== 'object' || Array.isArray(row.task_links)) throw new Error('无法核对需求回执')
  const remaining = new Set(input.task_ids)
  if (remaining.size !== input.task_ids.length) throw new Error('需求关联任务重复')
  for (const [id, version] of Object.entries(row.task_links)) {
    if (!id || id.trim() !== id || !Number.isSafeInteger(version) || version <= 0 || version > 0xffffffff ||
        (version % 2 === 1 && !remaining.delete(id))) throw new Error('无法核对需求关联任务')
  }
  if (remaining.size) throw new Error('需求回执遗漏关联任务')
  return row
}

/** 接收 draft（迭代草稿）和 reply（本次响应），返回周期和归属均可核对的迭代。不一致抛错。
 * 固定周期按自然日计算含首尾的末日，使用协调世界时日历运算，避免夏令时和闰月引起偏移。 */
export function confirmedIteration(draft: IterationDraft, reply: { scope: string; operation_id: string; iteration: Iteration }): Iteration {
  const row = reply?.iteration
  const { title, start, end, cadence } = draft.input
  const last = new Date(start + 'T00:00:00Z')
  if (!row?.id || !row.updated_at || reply.scope !== draft.scope || reply.operation_id !== draft.operation_id ||
      row.project_id !== draft.project_id || (draft.iteration_id && row.id !== draft.iteration_id) ||
      row.title !== title.trim() || row.start !== start || row.cadence !== cadence ||
      !Number.isFinite(last.getTime()) || last.toISOString().slice(0, 10) !== start ||
      (cadence === 'month' && last.getUTCDate() !== 1)) throw new Error('无法核对迭代回执')
  if (cadence === 'month') last.setUTCMonth(last.getUTCMonth() + 1, 0)
  else if (cadence !== 'custom') last.setUTCDate(last.getUTCDate() + (cadence === 'week' ? 6 : 13))
  if (row.end !== (cadence === 'custom' ? end : last.toISOString().slice(0, 10)) || row.end < start) {
    throw new Error('无法核对迭代结束日期')
  }
  return row
}

/** 接收 draft（原操作）和 receipt（宿主回执），返回已保存任务。身份、所属项目或操作号不一致时保留草稿。 */
export function confirmedTask(draft: TaskDraft, receipt: { scope: string; operation_id: string; task: Task }): Task {
  if (receipt?.scope !== draft.scope || receipt.operation_id !== draft.operation_id ||
      !receipt.task?.id || receipt.task.project_id !== draft.project_id || !matchesPlanFields(draft.input, receipt.task) ||
      (draft.input.status !== undefined && receipt.task.status !== draft.input.status) ||
      (draft.input.priority !== undefined && receipt.task.priority !== draft.input.priority) ||
      (draft.input.all_day !== undefined && receipt.task.all_day !== draft.input.all_day) ||
      (draft.milestone_operation_id ? !receipt.task.milestone_id :
        draft.input.milestone_id !== undefined && receipt.task.milestone_id !== draft.input.milestone_id) ||
      !workMatches(draft.input.work, receipt.task.work, draft.input.dependency_edit, draft.input.development_edit) ||
      (receipt.task.end_reason !== draft.input.end_reason || (draft.input.end_reason && receipt.task.status !== 'done')) ||
      (draft.input.iteration_id !== undefined && (receipt.task.work?.iteration_id ?? '') !== draft.input.iteration_id) ||
      (draft.input.task_type && draft.input.task_type !== (receipt.task.task_type ?? 'general')) ||
      (draft.task_id && receipt.task.id !== draft.task_id)) throw new Error('无法核对任务回执')
  return receipt.task
}

/** 接收 draft（解密后的计划），返回是否是能被任务引用的新建里程碑，无异常。编辑已有里程碑无需阻塞任务。 */
export function isNewMilestone(draft: PlanDraft): draft is MilestoneDraft & { milestone_id: '' } {
  return 'milestone_id' in draft && draft.milestone_id === ''
}

/** 接收 child 和 parent（两条计划草稿），按用户范围、项目及操作号判定依赖，无异常。重名不代表同一里程碑。 */
export function dependsOn(child: PlanDraft, parent: PlanDraft): boolean {
  return 'task_id' in child && isNewMilestone(parent) && child.scope === parent.scope &&
    child.project_id === parent.project_id && child.milestone_operation_id === parent.operation_id
}

/** 接收 draft（原里程碑操作）和 receipt（宿主回执），返回已确认记录。身份、项目或目标错误时抛错保留原文。 */
export function confirmedMilestone(draft: MilestoneDraft, receipt: { scope: string; operation_id: string; milestone: Milestone }): Milestone {
  if (receipt?.scope !== draft.scope || receipt.operation_id !== draft.operation_id ||
      !receipt.milestone?.id || receipt.milestone.project_id !== draft.project_id ||
      !matchesPlanFields(draft.input, receipt.milestone) ||
      (draft.input.done !== undefined && receipt.milestone.done !== draft.input.done) ||
      (draft.input.weight !== undefined && receipt.milestone.weight !== draft.input.weight) ||
      (draft.milestone_id && receipt.milestone.id !== draft.milestone_id)) throw new Error('无法核对里程碑回执')
  return receipt.milestone
}

/** 接收 draft（任务或里程碑）和 storage（浏览器存储），返回父操作是否尚有密文。存储受限时抛错。
 * 即使另一页正在发送父操作，或其密文已损坏而未出现在列表中，也不能让子任务跳过确认。
 */
export function waitingForMilestone(draft: PlanDraft, storage: Storage): boolean {
  return 'task_id' in draft && !!draft.milestone_operation_id &&
    storage.getItem(storageKey(draft.scope, draft.milestone_operation_id)) !== null
}

/** 接收 draft（位置草稿），返回仅含身份与拖动意图的请求体，无异常。禁止将展示字段当成任务更新发送。 */
export function positionBody({ scope, project_id, operation_id, position }: PositionDraft) {
  return { scope, project_id, operation_id, position }
}

/** 接收 draft（拖动时的快照）和 reply（宿主确认），返回核对过的回执。身份或计数异常时抛错，保留原草稿。 */
export function confirmedPosition(draft: PositionDraft, reply: PositionReply): PositionReply {
  if (reply?.scope !== draft.scope || reply.operation_id !== draft.operation_id || reply.project_id !== draft.project_id ||
      reply.task_id !== draft.position.id || !Number.isSafeInteger(reply.changed) || reply.changed < 0) {
    throw new Error('无法核对看板位置回执')
  }
  return reply
}

/** 接收 value（解密或宿主返回的未知值），判断是否为非空资料补丁，无异常。嵌套链接也只允许展示名与网址。 */
function validProjectPatch(value: unknown): value is ProjectPatch {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false
  const pairs = Object.entries(value)
  return pairs.length > 0 && pairs.every(([field, item]) => {
    if (!profileFields.some(key => key === field)) return false
    if (field === 'pinned') return typeof item === 'boolean'
    if (field === 'tags') return Array.isArray(item) && item.every(v => typeof v === 'string')
    if (field === 'links') return Array.isArray(item) && item.every(v => v && typeof v.label === 'string' &&
      typeof v.url === 'string' && Object.keys(v).length === 2)
    return typeof item === 'string'
  })
}

/** 接收 original（最初看到的项目）和 values（表单值），返回只含差异的补丁。链接夹带身份信息时拒绝落盘。
 * 保留明确取消置顶、解除绑定和清空集合的意图。未变的账号不能写回，否则会改动宿主的账号绑定时间。
 */
export function projectPatch(original: HubProject, values: ProjectPatch): ProjectPatch {
  const patch: ProjectPatch = {}
  for (const field of profileFields) {
    const value = values[field]
    if (value === undefined) continue
    const old = original[field] ?? (field === 'pinned' ? false : field === 'tags' || field === 'links' ? [] : '')
    if (JSON.stringify(value) === JSON.stringify(old)) continue
    if (field === 'tags' && values.tags) {
      patch.tags = [...new Set(values.tags.map(tag => tag.trim()).filter(Boolean))]
    } else if (field === 'links' && values.links) {
      patch.links = values.links.map(({ label, url }) => {
        const address = /^https?:\/\//i.test(url) ? url : 'https://' + url
        let parsed: URL
        try { parsed = new URL(address) } catch { throw new Error('请检查常用链接的网址') }
        if (parsed.username || parsed.password) throw new Error('请移除常用链接中的账号和密码')
        return { label: label || address, url: address }
      })
    } else {
      Object.assign(patch, { [field]: value })
    }
  }
  if (Object.keys(patch).length && !validProjectPatch(patch)) throw new Error('请检查项目资料格式')
  return patch
}

/** 接收 draft（资料草稿），返回只含身份、版本和差异的提交对象，无异常。原项目名称只作本机提示。 */
export function projectBody({ scope, project_id, operation_id, expected_updated_at, patch }: ProjectDraft) {
  return { scope, project_id, operation_id, expected_updated_at, patch }
}

/** 接收 draft 与 reply（原意图和资料回执），返回确认值。缺少字段、越权回填或目标错位时抛错保留密文。 */
export function confirmedProject(draft: ProjectDraft, reply: ProjectReply): ProjectReply {
  if (reply?.scope !== draft.scope || reply.operation_id !== draft.operation_id || reply.project_id !== draft.project_id ||
      !reply.updated_at || typeof reply.modified !== 'boolean' || !validProjectPatch(reply.patch) ||
      profileFields.some(key => JSON.stringify(draft.patch[key]) !== JSON.stringify(reply.patch[key]))) {
    throw new Error('无法核对项目资料回执')
  }
  return reply
}
