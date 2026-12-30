/** 项目导航的本地协议适配。贡献者只发布页面、入口和已授权的运行摘要，项目模块不读其他业务模块的实现和存储。 */
import type { ProjectLocalRuntime, ProjectRecord, ProjectRunStats, ProjectsNavItem, ProjectsNavSection } from './contract'

/** 接收 value（未知协议字段），返回是否可用作非空标识或文案，空白字符串按缺失处理，无异常。 */
function text(value: unknown): value is string {
  return typeof value === 'string' && value.trim().length > 0
}

// 宿主会先把旧部署和本机服务地址转换为这些页面键。扩展可能尚未挂载，也可能未随发行版安装。
// 仅识别已约定的完整键，不能按前缀拦截真实项目。服务库 services 在无扩展时仍可打开项目筛选列表。
const deploymentPages = new Set(['overview', 'deployments', 'hosts', 'init', 'cloudflare'])
const localPages = new Set(['local', 'local-services', 'local-settings'])

/** 接收 key（string，宿主解析的页面键）、builtins（内置页集合）、known（是否已有项目摘要）、
 * sections（当前已授权导航贡献）和 previous（上一已识别扩展键或空值），返回页面类型及有效贡献。
 * 扩展未就绪时保留原地址。首次遇到没有约定的标识仍按项目读取，避免旧项目深链等待整个目录加载。
 */
export function projectDestination(key: string, builtins: ReadonlySet<string>, known: boolean,
  sections: ProjectsNavSection[], previous: string | null) {
  if (builtins.has(key)) return { kind: 'builtin' } as const
  if (known) return { kind: 'project' } as const
  const owner = sectionOwner(sections, key)
  if (owner) return { kind: 'extension', owner } as const
  if (key === 'services') return { kind: 'services' } as const
  if (localPages.has(key)) return { kind: 'missing', title: '本机服务页面暂不可用' } as const
  if (deploymentPages.has(key)) return { kind: 'missing', title: '部署页面暂不可用' } as const
  if (previous === key || sections.some(section => section.items.some(item => item.id === key))) {
    return { kind: 'missing', title: '扩展页面暂不可用' } as const
  }
  return { kind: 'project' } as const
}

/** 接收 detail（未知宿主事件内容）与 route（当前地址解析结果），返回当下仍匹配的项目定位或空值。
 * 宿主可能排队等待模块加载。旧事件不能反过来切换页面，引用的对象归属与可见性仍由目标面板核对。
 */
export function projectReference(detail: unknown, route: { module: string | null; tab: string }) {
  if (route.module !== 'projects' || !route.tab || !detail || typeof detail !== 'object') return null
  const item = detail as { module?: unknown; tab?: unknown; ref?: unknown }
  if (item.module !== route.module || item.tab !== route.tab || !text(item.ref)) return null
  return { projectId: route.tab, ref: item.ref }
}

/** 接收 stats（可选项目统计表），返回脱离贡献者可变对象的本机快照。
 * 缺表、非法计数及读取异常使整份统计退回未知，否则缺少的项目可能被错误补成零实例。运行与故障可以重叠。 */
export function copyStats(stats?: Map<string, ProjectRunStats>) {
  if (!(stats instanceof Map)) return
  const copy = new Map<string, ProjectRunStats>()
  try {
    for (const [id, { total, running, bad, stopped, unknown }] of stats) {
      if (!text(id) || ![total, running, bad].every(n => Number.isSafeInteger(n) && n >= 0) || running > total || bad > total) return
      // 新端独立报告已停止和未采样数量。旧端不提供时保持缺项，不补造具体状态。
      if ([stopped, unknown].some(n => n !== undefined && (!Number.isSafeInteger(n) || n < 0 || n > total))) return
      if (running + (stopped ?? 0) + (unknown ?? 0) > total) return
      copy.set(id, { total, running, bad, ...(stopped === undefined ? {} : { stopped }), ...(unknown === undefined ? {} : { unknown }) })
    }
    return copy
  } catch {
    return
  }
}

/** 接收 receive（本次挂载独享的发布回调），返回发布与注销方法。注销后拒绝迟到结果，重复注销无副作用。
 * 每次挂载独立保存已核实的统计引用，导航变化不刷新同一批数据的采样时间。畸形描述直接撤下该贡献。 */
export function sectionPublisher(receive: (value: ProjectsNavSection | null) => void) {
  let active = true
  let published: ProjectsNavSection | null = null
  let generation = 0
  let previous: ProjectsNavSection['projectStats']
  let snapshot: ProjectsNavSection['projectStats']
  /** 接收 value（当前导航分区或空值），无返回值。协议外结构和取值异常只影响当前贡献者。 */
  function publish(value: ProjectsNavSection | null) {
    if (!active || value === published) return
    published = null
    const revision = ++generation
    /** 无参数，返回当前命令是否仍属于有效快照。主动撤回、同名重新发布和卸载都会使旧回调失效。 */
    const current = () => active && revision === generation
    if (!value) {
      previous = snapshot = undefined
      receive(null)
      return
    }
    let section: ProjectsNavSection
    try {
      if (!Array.isArray(value.items) || typeof value.owns !== 'function' || typeof value.page !== 'function') {
        receive(null)
        return
      }
      const items = value.items.filter(item => text(item?.id) && text(item.label)).map(item => ({
        id: item.id, label: item.label, icon: item.icon, place: item.place, after: item.after,
        section: text(item.section) ? item.section : undefined,
        badge: typeof item.badge === 'string' || typeof item.badge === 'number' ? item.badge : undefined,
        alert: !!item.alert, dot: !!item.dot, pulse: !!item.pulse,
      }))
      const actions = value.actions?.filter(action => text(action?.id) && text(action.label) && typeof action.run === 'function')
        .map(action => ({
          id: action.id, title: text(action.title) ? action.title : undefined, label: action.label, icon: action.icon,
          // 已经卸载的操作不能在下一工作区执行。保留实际返回值让调用方捕获异步拒绝。
          run: () => current() ? action.run() : undefined,
        }))
      const stats = value.projectStats
      if (previous !== stats) {
        snapshot = copyStats(stats)
        previous = stats
      }
      section = {
        items, actions, footer: value.footer,
        owns: key => current() ? value.owns(key) : null,
        page: key => current() ? value.page(key) : null,
        refresh: typeof value.refresh === 'function' ? () => current() ? value.refresh?.() : undefined : undefined,
        localRuntime: typeof value.localRuntime === 'function' ? project => {
          const result = current() ? value.localRuntime?.(project) : undefined
          if (!result) return
          const run = result.openRun
          if (typeof run !== 'function') return
          return { ...result, openRun: script => current() ? run.call(result, script) : undefined }
        } : undefined,
        deployTab: typeof value.deployTab === 'function' ? args => current() ? value.deployTab?.(args) : null : undefined,
        projectStats: snapshot, projectStatsReady: value.projectStatsReady === true && !!snapshot,
      }
    } catch {
      receive(null)
      return
    }
    published = value
    receive(section)
  }
  /** 无参数和返回值。先关闭发布通道再撤下旧快照，防止组件卸载后的异步结果重新注册操作。 */
  function dispose() {
    if (!active) return
    active = false
    published = null
    previous = snapshot = undefined
    receive(null)
  }
  /** 无参数。返回该贡献实例是否仍在工作区内挂载，用于屏蔽迟到导航，不改变宿主活动状态。 */
  function mounted() {
    return active
  }
  return { publish, dispose, mounted }
}

/** 接收 sections（按宿主顺序发布的分区）与 key（非内置页面键），返回首个有效归属。单个解析器异常时继续查找。 */
export function sectionOwner(sections: ProjectsNavSection[], key: string) {
  for (const section of sections) {
    try {
      const route = section.owns(key)
      if (route && text(route.nav) && text(route.label)) return { section, nav: route.nav, label: route.label }
    } catch {
      // 页面归属只用于导航，不得让不可用的提供方阻断项目详情和后续分区。
    }
  }
  return null
}

/** 接收已发布分区、内置和项目保留键，返回去重后的前置入口及普通入口。
 * 按 after 排列时用显式栈避免长链递归溢出。缺少锚点或形成环仍按首次发布顺序保留每个有效入口。 */
export function sectionItems(sections: ProjectsNavSection[], reserved: ReadonlySet<string>) {
  const seen = new Set<string>()
  const lead: ProjectsNavItem[] = []
  const tail = new Map<string, ProjectsNavItem>()
  for (const section of sections) {
    for (const item of section.items) {
      if (reserved.has(item.id) || seen.has(item.id)) continue
      seen.add(item.id)
      if (item.place === 'lead') lead.push(item)
      else tail.set(item.id, item)
    }
  }
  const roots: ProjectsNavItem[] = []
  const children = new Map<string, ProjectsNavItem[]>()
  for (const item of tail.values()) {
    if (!item.after || !tail.has(item.after)) roots.push(item)
    else {
      const group = children.get(item.after) ?? []
      group.push(item)
      children.set(item.after, group)
    }
  }
  const ordered: ProjectsNavItem[] = []
  for (const root of [...roots, ...tail.values()]) {
    const stack = [root]
    while (stack.length) {
      const item = stack.pop()!
      if (!tail.delete(item.id)) continue
      ordered.push(item)
      const next = children.get(item.id)
      if (next) for (let i = next.length - 1; i >= 0; i--) stack.push(next[i])
    }
  }
  return { lead, ordered }
}

/** 接收 run（可同步或异步完成的贡献操作）和 failed（无参失败通知），无返回值。
 * React 渲染错误边界无法捕获事件回调。命令可能已经执行，失败后只报告一次，不推测执行结果或自动重放。 */
export function invokeSection(run: () => unknown, failed: () => void) {
  try {
    // 失败通知不透传异常对象，其中可能包含本机路径、命令或第三方响应正文。
    void Promise.resolve(run()).catch(() => failed())
  } catch {
    failed()
  }
}

/** 接收 sections（已注册分区）、project（仅含本次授权的最小项目资料）及 failed（打开失败通知）。
 * 返回首个有效的本机运行摘要或 undefined。查询异常不影响项目导航，不把未加载的服务推断成停止。 */
export function localSection(sections: ProjectsNavSection[], project: ProjectRecord, failed: () => void): ProjectLocalRuntime | undefined {
  for (const section of sections) {
    try {
      const runtime = section.localRuntime?.({ ...project })
      if (!runtime || !Array.isArray(runtime.services) || typeof runtime.openRun !== 'function') continue
      const services = runtime.services.map(service => ({ name: service.name, status: { state: service.status.state } }))
      if (!services.every(service => text(service.name) && text(service.status.state))) continue
      return {
        services, loaded: runtime.loaded === true, card: runtime.card,
        openRun: script => invokeSection(() => runtime.openRun(script), failed),
      }
    } catch {
      // 贡献尚未就绪时允许后面的提供方继续解析，不能用上一个项目的本机路径或运行状态兜底。
    }
  }
}
