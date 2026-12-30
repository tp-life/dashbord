/** 全部项目的只读投影。所有视图从同一组快照得到显示顺序和可操作范围，不依赖路由或浏览器存储。 */
import type { ProjectSummary } from './api'
import type { ProjectRunStats } from './contract'

export type Layout = 'list' | 'compact' | 'cards' | 'groups'
export type SortKey = 'activity' | 'recent' | 'name' | 'dirty'
export type Source = 'any' | 'empty' | 'remote' | 'local' | 'git' | 'plain' | 'unchecked'
export type RunFilter = 'any' | 'running' | 'bad' | 'none' | 'stopped' | 'unknown'
export type Flag = 'dirty' | 'ahead' | 'behind' | 'error' | 'deploy' | 'pinned'
export const activeStages = { idea: '构思', planning: '规划', development: '开发', maintenance: '维护' } as const
export const stages = { ...activeStages, paused: '暂停', unset: '未设置' } as const
export const releaseStates = {
  pending: '平台待核对', unknown: '发布未确认', published: '正式发布回执', prerelease: '预发布回执',
  draft: '草稿回执', remote: '远端标签回执', local: '本地标签回执', planned: '计划无回执', none: '无版本计划',
} as const
export type ReleaseState = keyof typeof releaseStates
export type ListRelease = { project_id: string; updated_at: string; states: ReleaseState[] }
export type Releases = ReadonlyMap<string, ListRelease>

/** 接收 value（项目阶段编码），返回筛选键。未知编码不推定为某个已知阶段，无异常。 */
function stageKey(value?: string) {
  return value?.startsWith('paused:') ? 'paused' : value || 'unset'
}

/** 接收 value（阶段编码），返回中文标签。未知编码单独显示，暂停前阶段由设置页解析，无异常。 */
export function stageLabel(value?: string): string {
  const key = stageKey(value)
  return Object.hasOwn(stages, key) ? stages[key as keyof typeof stages] : '阶段未确认'
}

/** 接收项目 p 与只读回执索引 releases，返回可证实的状态集合。跨请求版本不一致时不能当作没有发布。 */
export function releaseOf(p: ProjectSummary, releases?: Releases): readonly ReleaseState[] {
  const item = releases?.get(p.id)
  return item && item.updated_at === p.updated_at && item.states.length ? item.states : ['unknown']
}

export type Column = 'stage' | 'release' | 'group' | 'tags' | 'task' | 'source' | 'activity' | 'instances'

/** 未命名的调整只在模块会话内保留。目标选择与确认回执不能随列表恢复。 */
export interface ListView {
  layout: Layout
  sort: SortKey
  query: string
  group: string
  tags: string[]
  flags: Flag[]
  archived: boolean
  stage: 'any' | keyof typeof stages
  release: 'any' | ReleaseState
  source: Source
  platform: string
  run: RunFilter
  collapsed: string[]
  hidden: Column[]
  width: number
}

export type ListAnchor = { id: string; before?: string; after?: string; index: number; top: number }
export type ListSession = { view: ListView; anchor?: ListAnchor }
export type ProjectActivity = { project_id: string; title: string; updated_at: string }
export type Directory = {
  groups: ReadonlyMap<string, unknown>
  labels: ReadonlyMap<string, string>
  members: ReadonlyMap<string, { group_id: string; updated_at: string }>
  loaded: boolean
  error: string
}
export type ListSection = { id: string; title: string; rows: ProjectSummary[]; closed: boolean }

/** 接收 deploy（boolean，旧服务入口），返回独立的默认列表配置，无异常。 */
export function defaultView(deploy = false): ListView {
  return { layout: 'list', sort: 'activity', query: '', group: '*', tags: [], flags: deploy ? ['deploy'] : [],
    archived: false, stage: 'any', release: 'any', source: 'any', platform: '', run: 'any', collapsed: [], hidden: [], width: 300 }
}

/** 接收 view（当前视图），返回窄屏面板中真正生效的条件数。面板外的搜索和排序不计数，未分组仍是有效条件。 */
export function filterCount(view: ListView): number {
  const fixed = [view.archived, view.stage !== 'any', view.release !== 'any', view.group !== '*',
    view.source !== 'any', !!view.platform, view.run !== 'any']
  return fixed.filter(Boolean).length + view.tags.length + view.flags.length
}

/** 接收 values（只读字符串集合）与 value（同类型项），返回切换该项后的新数组，不改动旧快照，无异常。 */
export function toggleValue<T extends string>(values: readonly T[], value: T): T[] {
  return values.includes(value) ? values.filter(item => item !== value) : [...values, value]
}

/** 接收 p（项目），返回可见的远端主机或空串。兼容 SSH 简写，不解析本机别名，不保留认证部分。 */
export function platformOf(p: ProjectSummary): string {
  const remote = p.repo_remote || ''
  if (remote.includes('://')) {
    try { return new URL(remote).host.toLowerCase() } catch { return '' }
  }
  return remote.match(/^(?:[^@/:]+@)?(\[[^\]]+\]|[^/:]+):/)?.[1]?.toLowerCase() || (p.github_repo ? 'github.com' : '')
}

/** 接收 p（项目）和 directory（项目组目录），返回稳定组标识、空串或 null。未读到成员时绝不推定为未分组。 */
export function groupOf(p: ProjectSummary, directory: Directory): string | null {
  if (!directory.loaded || directory.error) return null
  const member = directory.members.get(p.id)
  // 项目列表与目录由两个独立请求读取，必须同版才能据此决定某项是否落在已折叠的组内。
  if (!member || member.updated_at !== p.updated_at) return null
  // 组和成员可分批同步。只有目录中确实存在的已解散组才归入未分组，未收到组时不能扩大批量范围。
  if (!member.group_id || directory.groups.has(member.group_id)) return member.group_id
  return directory.labels.has(member.group_id) ? '' : null
}

/** 接收 p（项目），返回工作区变化数。失效的本机快照不参与排序及批量计数，无异常。 */
export function changes(p: ProjectSummary): number {
  const g = p.git
  return p.local_dir && g?.is_repo && !g.error ? g.changed + g.untracked + (g.conflicted || 0) : 0
}

/** 接收 p（项目）和 task（可选的当前任务），返回最近项目编辑、进行中任务更新或提交时间戳。无有效值时为零。 */
export function lastActivity(p: ProjectSummary, task?: ProjectActivity): number {
  return Math.max(0, Date.parse(p.updated_at) || 0, Date.parse(task?.updated_at || '') || 0,
    Date.parse(p.local_dir ? p.git?.head_at || '' : '') || 0)
}

/** 接收项目 p 和 source（来源筛选），返回是否匹配。未探测和探测错误均不得归为普通目录。 */
function matchSource(p: ProjectSummary, source: Source): boolean {
  const remote = !!(p.repo_remote || p.github_repo)
  switch (source) {
    case 'empty': return !p.local_dir && !remote
    case 'remote': return !p.local_dir && remote
    case 'local': return !!p.local_dir
    case 'git': return !!p.local_dir && !!p.git?.is_repo && !p.git.error
    case 'plain': return !!p.local_dir && !!p.git && !p.git.is_repo && !p.git.error
    case 'unchecked': return !!p.local_dir && !p.git
    default: return true
  }
}

/** 接收 run（实例条件）和 stats（可选汇总），返回是否匹配。故障和运行可同时存在，未取得统计不能匹配零实例。 */
function matchRun(run: RunFilter, stats?: ProjectRunStats): boolean {
  if (run === 'any') return true
  if (!stats) return run === 'unknown'
  switch (run) {
    case 'none': return stats.total === 0
    case 'bad': return stats.bad > 0
    case 'running': return stats.running > 0
    // 运行状态过期后仅代表缺少证据，不能把未采样或已失效的实例标记成主动停服。
    case 'unknown': return (stats.unknown ?? 0) > 0
    case 'stopped': return stats.total > 0 && stats.stopped === stats.total
    default: return false
  }
}

/** 接收 p（项目）和 flag（单个状态条件），返回是否匹配，空项目没有工作区错误。 */
function matchesFlag(p: ProjectSummary, flag: Flag): boolean {
  switch (flag) {
    case 'deploy': return p.kind === 'deploy'
    case 'pinned': return !!p.pinned
    case 'error': return !!p.local_dir && !!p.git?.error
    case 'dirty': return changes(p) > 0
    case 'ahead':
    case 'behind': return !!p.local_dir && !!p.git?.is_repo && !p.git.error && p.git[flag] > 0
  }
}

/** 接收 list（项目数组）、view（视图快照）、directory（组目录）、stats（已知实例摘要）、tasks（进行中任务）和可选 releases（发布回执）。
 * 返回分区及展开后的实际行。过滤、排序、分组与折叠顺序固定，所有操作入口只能使用 shown，不抛异常。
 */
export function projectList(list: ProjectSummary[], view: ListView, directory: Directory,
  stats: ReadonlyMap<string, ProjectRunStats>, tasks: ReadonlyMap<string, ProjectActivity>, releases?: Releases) {
  const terms = view.query.toLowerCase().split(/\s+/).filter(Boolean)
  const grouped = view.layout === 'groups'
  const rows = list.filter(p => {
    if (!!p.archived !== view.archived || (view.group !== '*' && groupOf(p, directory) !== view.group)) return false
    if (view.stage !== 'any' && stageKey(p.stage) !== view.stage) return false
    if (view.release !== 'any' && !releaseOf(p, releases).includes(view.release)) return false
    if (view.platform && platformOf(p) !== view.platform) return false
    if (!matchSource(p, view.source) || !matchRun(view.run, stats.get(p.id))) return false
    if (!view.flags.every(f => matchesFlag(p, f)) || !view.tags.every(tag => p.tags?.includes(tag))) return false
    if (!terms.length) return true
    const text = [p.name, p.slug, p.description, p.local_dir, p.github_repo, p.repo_remote, p.local_dir && p.git?.branch,
      ...(p.tags || [])].join('\n').toLowerCase()
    return terms.every(term => text.includes(term))
  })
  // 相同名称和时间仍按稳定标识决胜。刷新时后台响应顺序不影响相邻项定位。
  // 每次投影只解析一次日期，避免排序比较器反复处理长列表中的时间字段。
  const ranks = new Map<string, number>()
  for (const p of rows) {
    const value = view.sort === 'activity' ? lastActivity(p, tasks.get(p.id)) :
      view.sort === 'recent' ? Math.max(0, Date.parse(p.local_dir ? p.git?.head_at || '' : '') || 0) :
      view.sort === 'dirty' ? changes(p) : 0
    ranks.set(p.id, value)
  }
  rows.sort((a, b) => {
    if (!!a.pinned !== !!b.pinned) return a.pinned ? -1 : 1
    const delta = (ranks.get(b.id) ?? 0) - (ranks.get(a.id) ?? 0)
    return delta || a.name.localeCompare(b.name) || a.id.localeCompare(b.id)
  })
  const buckets = new Map<string, ListSection>()
  for (const p of rows) {
    const key = grouped ? groupOf(p, directory) : ''
    const id = key ?? '?'
    let section = buckets.get(id)
    if (!section) {
      const title = key === null ? '分组未确认' : key === '' ? '未分组' : directory.labels.get(key) || '未命名组'
      section = { id, title, rows: [], closed: grouped && view.collapsed.includes(id) }
      buckets.set(id, section)
    }
    section.rows.push(p)
  }
  const sections = [...buckets.values()].sort((a, b) => a.title.localeCompare(b.title) || a.id.localeCompare(b.id))
  return { sections, total: rows.length, shown: sections.flatMap(section => section.closed ? [] : section.rows) }
}

/** 接收 shown（当前可见项目）和 anchor（离开前的触发项），返回焦点目标标识或空值。
 * 项目归档、删除或移组后先找原来的相邻项，二者均不可见时才用邻近序号，绝不自动展开组或清除筛选。
 */
export function returnTarget(shown: ProjectSummary[], anchor: ListAnchor): string | undefined {
  for (const id of [anchor.id, anchor.after, anchor.before]) {
    if (id && shown.some(p => p.id === id)) return id
  }
  return shown[Math.min(anchor.index, shown.length - 1)]?.id
}

/** 视图协议只包含可跨设备重用的筛选条件与显示偏好，本机状态必须显式排除。 */
export type PortableView = Omit<ListView, 'query' | 'collapsed' | 'stage' | 'release'> & { name: string } & (
  { schema: 1 } | { schema: 2; stage: ListView['stage']; release: ListView['release'] }
)

/** 接收 view（当前列表）和 name（用户命名），返回独立便携副本，无异常。逐项拣选，新增会话字段不会自动上传。 */
export function portableView(view: ListView, name: string): PortableView {
  // 未使用新条件或隐藏列时沿用格式一，使已有视图重存后仍可在旧设备打开。
  const settings = {
    name: name.trim(), layout: view.layout, sort: view.sort, group: view.group,
    tags: [...view.tags], flags: [...view.flags], archived: view.archived, source: view.source,
    platform: view.platform, run: view.run, hidden: [...view.hidden], width: view.width,
  }
  return view.stage === 'any' && view.release === 'any' && !view.hidden.includes('stage') && !view.hidden.includes('release')
    ? { ...settings, schema: 1 }
    : { ...settings, schema: 2, stage: view.stage, release: view.release }
}

/** 接收 saved（服务端已校验的视图），返回全新会话条件。清除搜索与折叠，保留失效分组的原标识，无异常。 */
export function openView(saved: PortableView): ListView {
  const { layout, sort, group, tags, flags, archived, source, platform, run, hidden, width } = saved
  return { layout, sort, group, tags: [...tags], flags: [...flags], archived, source, platform, run,
    hidden: [...hidden], width, query: '', collapsed: [], stage: saved.schema === 2 ? saved.stage : 'any',
    release: saved.schema === 2 ? saved.release : 'any' }
}

/** 虚拟渲染只切分视图，不改变筛选结果。标题占独立行，已折叠组没有可以被键盘或批量操作命中的项目。 */
export type WindowEntry = { section: ListSection; project?: ProjectSummary }

/**
 * 接收 sections（已排序分区）和 layout（当前布局），返回有界的渲染片段，无异常。
 * 每段 24 行可被两列和三列卡片整除。分组标题也计入上限，避免很多单项目分组绕开可见区控制。
 */
export function projectWindows(sections: ListSection[], layout: Layout): WindowEntry[][] {
  const blocks: WindowEntry[][] = []
  /** 接收 entry（标题或项目行）并按顺序装入片段，无返回值或异常。 */
  function append(entry: WindowEntry) {
    if (!blocks.length || blocks[blocks.length - 1].length === 24) blocks.push([])
    blocks[blocks.length - 1].push(entry)
  }
  for (const section of sections) {
    if (layout === 'groups') append({ section })
    if (!section.closed) for (const project of section.rows) append({ section, project })
  }
  return blocks
}

/** 接收 projects（全目录）和 directory（项目组版本索引），返回活动成员数、待核实数与各组计数。
 * 只按同版本标识归组，已解散组显示为未分组。旧目录或缺失成员不能混入可操作的未分组范围，无异常。 */
export function portfolio(projects: ProjectSummary[], directory: Directory) {
  const counts = new Map<string, number>()
  let unknown = 0
  let total = 0
  for (const p of projects) {
    if (p.archived) continue
    total++
    const group = groupOf(p, directory)
    if (group === null) {
      unknown++
      continue
    }
    counts.set(group, (counts.get(group) ?? 0) + 1)
  }
  const groups = Array.from(counts, ([id, count]) => ({ id, count, name: id ? directory.labels.get(id) || '项目组' : '未分组' }))
  groups.sort((a, b) => b.count - a.count || a.name.localeCompare(b.name) || a.id.localeCompare(b.id))
  return { total, unknown, groups }
}
