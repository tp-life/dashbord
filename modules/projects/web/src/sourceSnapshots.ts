/** 本机源码和差异响应的归属核对。只使用当前请求和轻量清单，不能把旧目录、旧版本的正文交给定位入口。 */
export type SourceLocation = { path: string; head: string; workspace?: string; mode: 'browse' | 'history' | 'blame'; skip: number; large?: string; object?: string }
type Snapshot = { head: string; workspace: string; path: string; mode: string; skip: number; entry?: { name: string; object?: string }; lines?: string[]; origins?: unknown[] }
type Direction = { kind: string; ref: string }
type FileSide = { mode: string; object?: string; size?: number; modified?: number }
type FileChange = { path: string; status: string; left: FileSide; right: FileSide }
type Inventory = { base: string; target: string; version: string; workspace: string; items?: FileChange[]; detail?: FileChange }

/** 接收 request（源码位置）和 result（响应页），返回路径、模式、提交、工作树与分页是否一致，无异常。
 * 根目录或面包屑跳转可能没有对象号。从清单选中、翻页或切换模式后，文件对象也必须一致。逐行来源须与正文一一对应。 */
export function sourcePageMatches(request: SourceLocation, result: Snapshot): boolean {
  return !!result?.workspace && /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(result.head) && result.mode === request.mode && result.path === request.path &&
    result.skip === request.skip && (request.path ? result.entry?.name === request.path : !result.entry) &&
    (!request.object || request.object === result.entry?.object) &&
    (request.head ? result.head === request.head && result.workspace === request.workspace :
      request.mode === 'browse' && !request.path && !request.skip && !request.workspace) &&
    (request.mode !== 'blame' || (result.lines?.length ?? 0) === (result.origins?.length ?? 0))
}

/** 接收 side（用户选择的来源）和 resolved（服务端解析结果），返回是否符合可在本页验证的类型与提交约束。
 * 分支、标签和 HEAD 必须解析为完整提交，不能把可变引用名误当固定版本。无网络请求或异常。 */
function matchesEnd(side: Direction, resolved: string): boolean {
  if (side.kind === 'index' || side.kind === 'worktree') return resolved === side.kind
  return /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(resolved) &&
    (side.kind !== 'commit' || side.ref === 'HEAD' || side.ref === resolved)
}

/** 接收 item（清单一侧的 FileSide）和 detail（详情对应侧），返回是否仍为同一对象，缺失时返回假。
 * 删除或新增的空侧在详情里会去掉全零对象号。提交对象的大小在详情中才读取，只有工作树使用清单中的大小和修改时间。 */
function sameSide(item: FileSide, detail?: FileSide): boolean {
  if (!detail || item.mode !== detail.mode) return false
  // 冲突只返回原始清单，不经过普通文件的元数据读取，因而空侧可能仍带原零对象号。
  if (item.mode === '000000') return !detail.object || item.object === detail.object
  if (item.object || detail.object) return item.object === detail.object
  return item.size === detail.size && item.modified === detail.modified
}

/** 接收 base、target（两端选择）、path（相对路径或空串）、previous（可选原清单）和 result（响应）。
 * 返回清单或文件详情是否属于原方向与同一工作树。错位响应按失效处理，不用于显示图片、补丁或编辑器行号。 */
export function compareViewMatches(base: Direction, target: Direction, path: string, previous: Inventory | undefined, result: Inventory): boolean {
  if (!result?.version || !result.workspace || !matchesEnd(base, result.base) || !matchesEnd(target, result.target)) return false
  if (!path) return !result.detail && (result.items === undefined || (Array.isArray(result.items) &&
    result.items.every(item => !!item?.path && !!item.left?.mode && !!item.right?.mode)))
  const item = previous?.items?.find(entry => entry.path === path)
  const detail = result.detail
  return !!previous && !!item && !!detail && previous.version === result.version && previous.workspace === result.workspace &&
    previous.base === result.base && previous.target === result.target && detail.path === path && item.status === detail.status &&
    sameSide(item.left, detail.left) && sameSide(item.right, detail.right)
}
