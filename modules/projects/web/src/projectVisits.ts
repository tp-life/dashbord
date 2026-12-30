/** 研发导航和本机访问记录的纯规则。只保存定位标识，不保存项目名称、任务正文、分支、目录或可执行动作。 */
/** 一级区域只负责组织入口。浏览器保存和宿主深链仍使用具体页签，切换布局不会丢失所在位置。 */
export const AREAS = [
  { value: 'overview', label: '概览' },
  { value: 'plan', label: '计划' },
  { value: 'code', label: '代码' },
  { value: 'collab', label: '协作' },
  { value: 'run', label: '运行' },
  { value: 'publish', label: '发布' },
  { value: 'resources', label: '资料' },
  { value: 'settings', label: '设置' },
] as const
export type DetailArea = typeof AREAS[number]['value']

export const TABS = [
  { value: 'overview', label: '概览', area: 'overview' },
  { value: 'plan', label: '计划', area: 'plan' },
  { value: 'changes', label: '改动', area: 'code' },
  { value: 'commits', label: '提交', area: 'code' },
  { value: 'branches', label: '分支', area: 'code' },
  { value: 'collab', label: '协作', area: 'collab' },
  { value: 'scripts', label: '命令', area: 'run' },
  { value: 'services', label: '本机服务', area: 'run' },
  { value: 'release', label: '发布中心', area: 'publish' },
  { value: 'ci', label: 'CI', area: 'publish' },
  { value: 'deploy', label: '部署', area: 'publish' },
  { value: 'resources', label: '资料', area: 'resources' },
  { value: 'settings', label: '设置', area: 'settings' },
] as const satisfies readonly { value: string; label: string; area: DetailArea }[]

export type DetailTab = typeof TABS[number]['value']
export type Visit = { id: string; tab: DetailTab; at: number; ref?: string }
export type VisitTarget = { git: boolean; platform: boolean; deploy: boolean; services: boolean }

/** 接收当前仓库、平台和模块能力，返回允许展示的具体页签。无目录也能查看版本计划和维护自定义命令，执行权限由操作入口单独核对。 */
export function availableTabs({ git, platform, deploy, services }: VisitTarget): DetailTab[] {
  const allowed: Record<DetailTab, boolean> = {
    overview: true, plan: true, resources: true, settings: true,
    changes: git, commits: git, branches: git, release: true,
    collab: platform, ci: platform || git, scripts: true, services, deploy,
  }
  return TABS.filter(item => allowed[item.value]).map(item => item.value)
}

/** 接收 tabs（已核对的页签），按设计顺序返回非空区域及其子项。模块停用时自然移除对应入口，无异常。 */
export function detailAreas(tabs: DetailTab[]) {
  return AREAS.map(area => ({
    ...area, items: TABS.filter(item => item.area === area.value && tabs.includes(item.value)),
  })).filter(area => area.items.length > 0)
}

/** 接收目标 tab（具体页签），返回未满足的前置条件。仅作为不可用提示，不触发查权或本机操作。 */
export function unavailableHint(tab: DetailTab): string {
  if (tab === 'deploy') return '部署模块尚未就绪或未启用。'
  if (tab === 'services') return '需要有效的本机路径和已启用的本机服务模块。'
  if (tab === 'collab' || tab === 'ci') return '需要先关联支持的远端仓库，平台与账号权限由服务端核对。'
  return '需要可用的本机 Git 工作树，请先检查项目路径或克隆仓库。'
}

/** 接收 ref（外部导航字符串），返回请求查看的页签。陌生标识只回计划，不解析为操作，无异常。 */
export function referenceTab(ref: string): DetailTab {
  if (ref.startsWith('tab:')) return TABS.find(item => item.value === ref.slice(4))?.value ?? 'plan'
  if (ref === 'deploy' || ref.startsWith('deploy:')) return 'deploy'
  if (ref.startsWith('run:')) return 'ci'
  if (/^commit:(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(ref)) return 'commits'
  if (ref.startsWith('script:') || /^workflow:[a-zA-Z0-9_-]{1,128}$/.test(ref)) return 'scripts'
  if (ref === 'release' || /^release:[0-9a-f]{64}$/.test(ref)) return 'release'
  return 'plan'
}

/** 接收 value（未知输入），返回是否为可导航的计划引用。拒绝命令、运行、部署动作和多段参数，无异常。 */
export function planReference(value: unknown): value is string {
  return typeof value === 'string' && /^(task|milestone|requirement):[A-Za-z0-9_.-]{1,128}$/.test(value)
}

/** 接收 raw（本机存储字符串），返回排重后的合法访问记录。损坏条目跳过，旧无身份记录不得归入新用户。 */
export function readVisits(raw: string | null): Visit[] {
  try {
    const rows: unknown = JSON.parse(raw || '[]')
    if (!Array.isArray(rows)) return []
    const result: Visit[] = []
    for (const row of rows) {
      if (!row || typeof row.id !== 'string' || !/^[A-Za-z0-9_.-]{1,128}$/.test(row.id)) continue
      if (!Number.isSafeInteger(row.at) || row.at <= 0 || row.at > 8640000000000000 || result.some(v => v.id === row.id)) continue
      const tab = TABS.find(t => t.value === row.tab)?.value
      if (!tab) continue
      result.push({ id: row.id, tab, at: row.at, ref: planReference(row.ref) ? row.ref : undefined })
      if (result.length === 20) break
    }
    return result
  } catch {
    return []
  }
}

/** 接收 visits（当前访问顺序）及 next（刚显示的位置），返回至多二十个项目。切换页签保留上次实际打开的计划项，无异常。 */
export function recordVisit(visits: Visit[], next: Visit): Visit[] {
  const old = visits.find(v => v.id === next.id)
  const ref = planReference(next.ref) ? next.ref : old?.ref
  return [{ id: next.id, tab: next.tab, at: next.at, ref }, ...visits.filter(v => v.id !== next.id)].slice(0, 20)
}
