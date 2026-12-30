/** 源码模块的仓库能力和视图协议。仅供本模块内部使用，消费方按版本独立定义消息，v1 只增加可选字段。 */

export interface CodelabFrontendCapabilities {
  /** 打开已导入项目的文件，不隐式创建阅读仓库。 */
  'codelab.open_project_file.v1': { req: { project_id: string; file: string; head: string; line: number }; res: { opened: boolean } }
  /** Adds a remote repository to 源码阅读 (cloned in the background when auto_clone). */
  'codelab.add_repo.v1': { req: { remote_url: string; auto_clone?: boolean; note?: string }; res: { existed: boolean; repo_id: string } }
  /** The repositories in 源码阅读 (reading progress and next step included). */
  'codelab.list_repos.v1': { req: Record<string, never>; res: { items: CodelabRepoSummary[] } }
}

/** A repository as codelab.list_repos.v1 lists it (more fields may follow). */
export interface CodelabRepoSummary {
  id: string
  display_name?: string
  lang?: string
  description?: string
  cloned?: boolean
  updated_at?: number | string
  last_active_at?: number
  progress?: { done?: number; total?: number }
  next_step?: { file: string; line?: number; [key: string]: any } | null
  [key: string]: any
}

/** Slots codelab declares (`panel` slots). */
export type CodelabSlotId =
  /** Renders a Mermaid diagram (e.g. 笔记's renderer); the source is shown when nobody contributes. */
  'codelab.diagram.renderers'

/** Payload of `codelab.diagram.renderers`. */
export interface CodelabDiagramPayload {
  code: string
  title?: string
}
