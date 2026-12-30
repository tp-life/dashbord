/** 项目资料只保留当前窗口获准的目录与共享标题。项目版本及身份摘要只作请求比对，不能代替服务端授权。 */
import type { ProjectNoteNode, ProjectNoteTree } from './api'

export type KnowledgePage = {
  project_id: string
  scope: string
  items: { id: string; header?: ProjectNoteNode }[]
  headers_unavailable: boolean
  updated_at: string
  next: string
}

/** 接收版本摘要和项目归属，返回是否可用于当前项目的后续操作。旧服务缺少范围时拒绝继续，无异常。 */
function matchesProject(value: { project_id: string; scope: string }, project: string) {
  return !!project && value?.project_id === project && typeof value.scope === 'string' && /^[a-f0-9]{64}$/.test(value.scope)
}

/** 接收节点、所属父页标识及期望深度，返回标题与导航身份是否完整。空标题允许显示为无标题，异常字段不展示。 */
function validNode(node: ProjectNoteNode, parent: string, depth: number) {
  return typeof node?.id === 'string' && !!node.id.trim() && (node.parent_id ?? '') === parent &&
    node.depth === depth && typeof node.title === 'string' && typeof node.updated_at === 'string' &&
    Number.isFinite(Date.parse(node.updated_at))
}

/** 接收主树回执、项目和预期根标识，返回整棵目录是否属于本次读取。拒绝孤立节点、重复标识和无权状态夹带的标题，无异常。 */
export function matchesNoteTree(tree: ProjectNoteTree, project: string, binding: string) {
  if (!matchesProject(tree, project) || tree.note_id !== binding || !Array.isArray(tree.children)) return false
  if (tree.status !== 'linked') {
    return tree.root == null && !tree.children.length &&
      (binding ? ['missing', 'denied', 'unavailable'].includes(tree.status) : tree.status === 'unlinked')
  }
  if (!binding || tree.root?.id !== binding || !validNode(tree.root, '', 0)) return false
  const depths = new Map([[binding, 0]])
  for (const item of tree.children) {
    const parent = item?.parent_id
    const depth = parent ? depths.get(parent) : undefined
    if (!parent || depth === undefined || depth >= 6 || depths.has(item.id) || !validNode(item, parent, depth + 1)) return false
    depths.set(item.id, depth + 1)
  }
  return true
}

/** 接收共享页、项目标识和上一页末项，返回整页是否可展示。缺授权的单篇允许解除，错配标题或游标则整页拒绝，无异常。 */
export function matchesKnowledgePage(page: KnowledgePage, project: string, after: string) {
  if (!matchesProject(page, project) || !Array.isArray(page.items) || page.items.length > 25 ||
      typeof page.updated_at !== 'string' || !Number.isFinite(Date.parse(page.updated_at)) ||
      typeof page.headers_unavailable !== 'boolean' || typeof page.next !== 'string') return false
  // 服务端按 UTF-8 字节排序。按码点比较可避免增补字符落在代理项区间而造成错误的翻页判断。
  let previous = after
  for (const item of page.items) {
    if (typeof item?.id !== 'string' || !item.id.trim() || item.id !== item.id.trim()) return false
    const a = Array.from(previous)
    const b = Array.from(item.id)
    let i = 0
    while (i < a.length && a[i] === b[i]) i++
    if (i === b.length || i < a.length && a[i].codePointAt(0)! >= b[i].codePointAt(0)!) return false
    if (item.header != null && (page.headers_unavailable || item.header.id !== item.id || !validNode(item.header, '', 0))) return false
    previous = item.id
  }
  return !page.next || page.items.length === 25 && page.next === previous
}
