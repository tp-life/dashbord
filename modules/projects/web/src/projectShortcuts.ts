/** 项目键位只映射到已知的界面动作。输入法、组合键、原生确认和关闭始终由原控件处理。 */
export type Shortcut = 'search' | 'task' | 'switch' | 'changes' | 'branches' | 'scripts' | 'previous' | 'next' | 'help'
export type Binding = { id: Shortcut; label: string; key: string; default_key: string }
export type ShortcutSet = { items: Binding[]; revisions: Record<string, string>; pending: boolean }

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
