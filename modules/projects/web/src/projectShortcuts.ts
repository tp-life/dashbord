/** 项目键位只映射到已知的界面动作。输入法、组合键、原生确认和关闭始终由原控件处理。 */
export type Shortcut = 'search' | 'task' | 'switch' | 'changes' | 'branches' | 'scripts' | 'previous' | 'next' | 'help'
export type Binding = { id: Shortcut; label: string; key: string; default_key: string }
export type ShortcutSet = { items: Binding[]; revisions: Record<string, string>; pending: boolean }

const actions: Shortcut[] = ['search', 'task', 'switch', 'changes', 'branches', 'scripts', 'previous', 'next', 'help']

/** 接收 data（宿主返回的完整键位表），返回可编辑的设置。协议缺项、未知动作或损坏的版本抛错，
 * 避免按不完整的基线覆盖其他设备的选择。合法的跨端键位碰撞留给用户逐项处理。 */
export function checkedShortcuts(data: ShortcutSet): ShortcutSet {
  const keys = /^[a-z/?]$/
  if (!Array.isArray(data?.items) || data.items.length !== actions.length ||
      typeof data.pending !== 'boolean' || !data.revisions || typeof data.revisions !== 'object' || Array.isArray(data.revisions) ||
      Object.entries(data.revisions).some(([id, version]) => !actions.includes(id as Shortcut) || typeof version !== 'string') ||
      !actions.every(id => data.items.some(item => item?.id === id && typeof item.label === 'string' && item.label.trim() &&
        typeof item.default_key === 'string' && keys.test(item.default_key) &&
        typeof item.key === 'string' && (!item.key || keys.test(item.key))))) {
    throw new Error('项目快捷键不完整，请重新读取')
  }
  return data
}

/** 接收 event（任务输入框的原生键盘事件），返回是否由用户单次按下回车提交，无异常。
 * 部分输入法在候选确认时已经重置组合状态，但仍上报 229。此时回车只完成输入，不能创建任务。 */
export function quickTaskEnter(event: KeyboardEvent): boolean {
  return event.key === 'Enter' && !event.defaultPrevented && !event.repeat && !event.isComposing && event.keyCode !== 229 &&
    !event.ctrlKey && !event.metaKey && !event.altKey && !event.shiftKey
}

/** 接收 event（浏览器按键事件），返回规范单键或空字符串。兼容仍以 229 表示组合输入的浏览器，无异常。 */
export function shortcutKey(event: KeyboardEvent): string {
  if (event.defaultPrevented || event.repeat || event.isComposing || event.keyCode === 229 ||
      event.metaKey || event.ctrlKey || event.altKey || (event.shiftKey && event.key !== '?')) return ''
  return /^[a-zA-Z/?]$/.test(event.key) ? event.key.toLowerCase() : ''
}

/** 接收 items（本机或合入后的键位），返回发生碰撞的键集合。空键为停用，多个停用项互不影响，无异常。 */
export function conflictingKeys(items: Binding[]): Set<string> {
  const used = new Set<string>()
  const collisions = new Set<string>()
  for (const item of items) {
    if (!item.key) continue
    if (used.has(item.key)) collisions.add(item.key)
    used.add(item.key)
  }
  return collisions
}

/** 接收 items（键位）与 key（规范单键），返回唯一匹配的动作或空。跨端冲突时不能靠遍历顺序选取动作，无异常。 */
export function shortcutAction(items: Binding[], key: string): Shortcut | undefined {
  if (!key) return
  const matches = items.filter(item => item.key === key)
  if (matches.length === 1) return matches[0].id
}

/** 接收 projects（目录摘要）和 query（查询词），返回未归档的匹配摘要。只搜索名称、短名和标签，无异常。 */
export function switchMatches<T extends { name: string; slug?: string; tags?: string[] | null; archived?: boolean }>(projects: T[], query: string): T[] {
  const terms = query.toLowerCase().trim().split(/\s+/)
  return projects.filter(project => {
    if (project.archived) return false
    const text = [project.name, project.slug, ...(project.tags || [])].join(' ').toLowerCase()
    return terms.every(term => text.includes(term))
  })
}

/** 接收 count（匹配数）和 index（选中位置，负值表示需重选），返回最多六十项的左闭右开区间，无异常。
 * 目录更新可能把当前选择移到末尾，使用整页边界，避免为了保留焦点一次挂载数千个控件。 */
export function switchWindow(count: number, index: number) {
  const start = Math.floor(Math.max(0, Math.min(count - 1, index)) / 60) * 60
  return { start, end: Math.min(count, start + 60) }
}
