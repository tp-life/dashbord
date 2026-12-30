/** 研发引用只含类别和项目内稳定目标。设备选择与平台观察结果独立，不从 CI 状态推断任务验收。 */
import type { TaskWork } from './api'

// 平台键由服务端按来源和对象数字标识生成。网址随仓库改名变化，键保持不变。
const platformKey = /^[0-9a-f]{8}-[0-9a-f]{4}-8[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/

export const developmentKinds = { branch: '分支', commit: '提交', review: 'PR / MR', ci: 'CI 运行' } as const
export type DevelopmentKind = keyof typeof developmentKinds

/** 将 work（可选任务明细）中的已确认引用转换为稳定有序的字符串数组，无错误。删除历史只保留在仓储。 */
export function activeDevelopment(work?: TaskWork): string[] {
  return Object.values(work?.development ?? {}).flatMap(row => row.version % 2 === 1 && row.value ? [row.value] : []).sort()
}

/** 接收 kind（类别）、raw（手填值或平台候选）和 identity（可选的平台对象键），返回可提交的键。非法类型、短提交及可能携带凭据的链接抛错。 */
export function developmentKey(kind: DevelopmentKind, raw: string, identity?: string): string {
  const target = raw.trim()
  if (identity !== undefined && (!(kind === 'review' || kind === 'ci') || !platformKey.test(identity) || !target.startsWith('https://'))) {
    throw new Error('无法确认平台对象，请手动填写链接')
  }
  const key = kind + ':' + target
  if (!target || new TextEncoder().encode(key).length > 256 || /[\s\\\p{Cc}]/u.test(target)) throw new Error('请核对目标，含类别最多 256 字节')
  if (target.startsWith('https://')) {
    let url: URL
    try { url = new URL(target) } catch { throw new Error('请填写完整的 HTTPS 网页地址') }
    if (!target.split('/')[2] || !url.hostname || url.pathname === '/' || url.username || url.password || /[?#]/.test(target) || target.split('/')[2]?.includes('@')) {
      throw new Error('请使用不含凭据、参数和片段的 HTTPS 页面地址')
    }
    return identity ? kind + ':' + identity + ':' + target : key
  }
  if (kind === 'commit' && /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(target)) return key
  if (kind === 'branch' && !/^[-]|[~^:?*\[]|\.\.|@\{|\.$|^HEAD$|^@$/.test(target) &&
      target.split('/').every(part => part && !part.startsWith('.') && !part.endsWith('.lock'))) return key
  throw new Error('请填写分支名、完整小写提交标识或无参数的 HTTPS 页面地址')
}

/** 接收 key（持久化键），返回只读展示数据。异常或旧格式降级为纯文本，绝不生成可点击的非网页链接。 */
export function developmentTarget(key: string) {
  const pos = key.indexOf(':')
  const kind = key.slice(0, pos) as DevelopmentKind
  const raw = key.slice(pos + 1)
  const identity = platformKey.test(raw.slice(0, 36)) && raw.slice(36).startsWith(':https://') ? raw.slice(0, 36) : undefined
  const value = identity ? raw.slice(37) : raw
  try {
    if (pos > 0 && Object.hasOwn(developmentKinds, kind) && developmentKey(kind, value, identity) === key) {
      return { kind, identity, label: developmentKinds[kind], value, href: value.startsWith('https://') ? value : undefined }
    }
  } catch { /* 保留无法解析的原始引用，允许解除。 */ }
  return { label: '待核对', value: key, href: undefined }
}

/** 接收 selected（当前选择）和 key（通过校验的新引用），返回去重后的选择，无异常。
 * 平台身份相同时原位更新地址，同页手工链接可升级为平台引用。手动添加相同页面不能抹掉已有身份。 */
export function selectDevelopment(selected: string[], key: string): string[] {
  const next = developmentTarget(key)
  if (!next.kind || selected.includes(key)) return selected
  const keep: string[] = []
  for (const item of selected) {
    const old = developmentTarget(item)
    if (old.kind === next.kind) {
      if (!next.identity && next.value === old.value) return selected
      if (next.identity && (old.identity === next.identity || (!old.identity && old.value === next.value))) continue
    }
    keep.push(item)
  }
  return [...keep, key]
}

/** 临时定位信息只在当前计划页存在。seq 区分同一任务连续两次导航，version 用于发现保留草稿与当前引用不一致。 */
export type DevelopmentFocus = { task: string; key: string; seq: number; version: number }

/** 接收 event（来源事件标识）与 task（所属任务标识），返回合法的研发定位键或空串。
 * 导航和游标只能包含已有身份，禁止把网页、分支名和命令夹带到宿主导航记录里。
 */
export function developmentEventKey(event: string, task: string): string {
  if (!/^[A-Za-z0-9_.-]{1,128}$/.test(task) || !event.startsWith(task + ':')) return ''
  const key = event.slice(task.length + 1)
  const [kind, identity] = key.split(':')
  if (!kind || !identity || key !== kind + ':' + identity || !Object.hasOwn(developmentKinds, kind)) return ''
  if (/^[0-9a-f]{64}$/.test(identity)) return key
  return (kind === 'review' || kind === 'ci') && platformKey.test(identity) ? key : ''
}

/** 接收 focus（定位请求）、work（当前编辑快照）与 selected（未提交的选择），返回可定位的完整表单值或空串。
 * 已解除、平台地址已更新、旧草稿版本不一致时都提示用户核对，不按显示标题或地址前缀替换目标。
 */
export function focusedDevelopment(focus: DevelopmentFocus, work: TaskWork | undefined, selected: string[]): string {
  const row = work?.development?.[focus.key]
  if (!row?.value || row.version !== focus.version || row.version % 2 !== 1 || !selected.includes(row.value)) return ''
  const target = developmentTarget(row.value)
  if (!target.kind || !focus.key.startsWith(target.kind + ':')) return ''
  if (target.identity && focus.key !== target.kind + ':' + target.identity) return ''
  return row.value
}

/** 单页只携带可导航的任务和当前核对范围。定位键不可包含原始网址，服务端不会返回任务正文。 */
export type LinkedTaskPage = {
  tasks: { id: string; title: string; number: number; key: string; manual?: boolean }[]
  next?: string
  scope: string
  platform: boolean
  manual: boolean
}

/** 接收 reply（服务端页）、kind（平台行类型）、scope（首次核对范围）与 after（上一页末项）。
 * 返回是否可以展示整页。次序、身份类别或游标不一致时拒绝混页，避免跳过任务或在翻页时回到同一批记录。
 */
export function validLinkedTasks(reply: LinkedTaskPage, kind: 'ci' | 'review', scope: string, after: string): boolean {
  if (!reply || typeof reply.scope !== 'string' || !/^[a-f0-9]{64}$/.test(reply.scope) || (scope && scope !== reply.scope) ||
      typeof reply.manual !== 'boolean' || typeof reply.platform !== 'boolean' || !(reply.manual || reply.platform) ||
      !Array.isArray(reply.tasks) || reply.tasks.length > 20) return false
  let previous = after
  for (const row of reply.tasks) {
    if (!row || typeof row.id !== 'string' || row.id <= previous || typeof row.title !== 'string' ||
        !Number.isSafeInteger(row.number) || row.number < 1 || typeof row.key !== 'string' || !row.key.startsWith(kind + ':') ||
        developmentEventKey(row.id + ':' + row.key, row.id) !== row.key) return false
    const manual = row.key.length === kind.length + 65
    if ((row.manual ?? false) !== manual || !(manual ? reply.manual : reply.platform)) return false
    previous = row.id
  }
  return reply.next === undefined || (reply.tasks.length === 20 && reply.next === previous)
}
