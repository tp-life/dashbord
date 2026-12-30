/** 项目侧栏按完整目录进行本机查找，搜索条件不写入浏览历史或同步设置。 */
import type { ProjectSummary } from './api'

/** 接收 projects（当前可见权限下的完整目录）和 query（输入文本），返回匹配项目，空条件返回空数组，无异常。
 * 多个词同时匹配，优先精确名称、短名、活动项目与置顶项。搜索不匹配本机路径、命令或平台凭据。 */
export function sidebarMatches(projects: ProjectSummary[], query: string) {
  const text = query.trim().toLowerCase()
  if (!text) return []
  const words = text.split(/\s+/)
  const matches: { project: ProjectSummary; rank: number }[] = []
  for (const project of projects) {
    const name = project.name.toLowerCase()
    const slug = project.slug.toLowerCase()
    const value = [name, slug, ...(project.tags ?? [])].join('\n').toLowerCase()
    if (!words.every(word => value.includes(word))) continue
    const rank = (name === text || slug === text ? 0 : 4) + (project.archived ? 2 : 0) + (project.pinned ? 0 : 1)
    matches.push({ project, rank })
  }
  matches.sort((a, b) => a.rank - b.rank || a.project.name.localeCompare(b.project.name) || a.project.id.localeCompare(b.project.id))
  return matches.map(item => item.project)
}
