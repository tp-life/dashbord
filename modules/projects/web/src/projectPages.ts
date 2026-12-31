/** 目录页按标识读取，整轮完成后才交给筛选和批量选择，首批只允许打开单项。调用方负责取消已被替代的请求。 */
import type { ProjectSummary } from './api'

/** 接收 err（未知请求异常），返回项目授权是否已经失效，无异常。
 * 模块停用是明确拒绝。普通版本冲突、目标不存在和网络超时均应允许用户继续核对本机草稿。 */
export function projectAccessDenied(err: unknown): boolean {
  const failure = err as { status?: number; code?: string; message?: string } | null
  return failure?.status === 401 || failure?.status === 403 ||
    (failure?.status === 409 && (failure.code === 'module_disabled' || failure.message === 'module_disabled'))
}

/** 从 item（摘要或完整写入回执）提取目录数据，返回新对象。只保留列表所需字段，不将配置带入长期页面状态。 */
export function projectSummary(item: ProjectSummary): ProjectSummary {
  const { id, name, slug, description, service_type, local_dir, updated_at, kind,
    repo_remote, github_repo, tags, stage, archived, pinned, git } = item
  return { id, name, slug, description, service_type, local_dir, updated_at, kind,
    repo_remote, github_repo, tags, stage, archived, pinned,
    git: git && { is_repo: git.is_repo, branch: git.branch, detached: git.detached, upstream: git.upstream,
      ahead: git.ahead, behind: git.behind, changed: git.changed, untracked: git.untracked, conflicted: git.conflicted,
      head_sha: git.head_sha, head_msg: git.head_msg, head_at: git.head_at, checked_at: git.checked_at,
      // 未提交时长从首次发现计算。摘要回填和整页读取都必须保留该时刻与所属分支的证据。
      dirty_since: git.dirty_since, risk_binding: git.risk_binding,
      error: git.error ? '仓库检查失败，请打开项目核对' : undefined } }
}

export type ProjectPage = { revision: string; items: ProjectSummary[]; next?: string }

/**
 * 接收 read（按 after 和 revision 读取下一页的异步函数）、signal（取消信号）及 preview（只读首批回调），返回完整目录。
 * 版本变化最多重读一轮，不重试授权、断网或其他失败。拒绝重复身份与回环游标，防止重复提交或无限翻页。
 */
export async function loadProjectPages(read: (after: string, revision: string) => Promise<ProjectPage>, signal: AbortSignal,
  preview?: (items: ProjectSummary[]) => void): Promise<ProjectSummary[]> {
  for (let attempt = 0; ; attempt++) {
    const list: ProjectSummary[] = []
    const seen = new Set<string>()
    let after = ''
    let revision = ''
    try {
      do {
        signal.throwIfAborted()
        const page = await read(after, revision)
        signal.throwIfAborted()
        if (!page.revision || (revision && revision !== page.revision)) throw new Error('项目目录版本不一致，请刷新。')
        revision = page.revision
        for (const item of page.items) {
          if (!item.id || seen.has(item.id)) throw new Error('项目目录存在重复或无效标识，请刷新。')
          seen.add(item.id)
          list.push(item)
        }
        const first = !after
        after = page.next || ''
        if (after && page.items.at(-1)?.id !== after) throw new Error('项目游标已失效，请刷新。')
        // 只有首屏存在后续页时才发布临时入口。独立数组不随续页变化，禁止作为筛选总数和操作范围。
        if (first && after) preview?.(page.items.filter(item => !item.archived))
      } while (after)
      return list.sort((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id))
    } catch (cause) {
      if (!signal.aborted) preview?.([])
      // 宿主也用 409 表示模块已停用。收到明确拒绝后必须交回页面锁定，不能用重读成功掩盖撤权。
      if (signal.aborted || attempt > 0 || projectAccessDenied(cause) || (cause as { status?: number })?.status !== 409) throw cause
    }
  }
}
