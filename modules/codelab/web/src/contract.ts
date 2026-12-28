/*
 * 源码's frontend contract (Phase 3C): capabilities other modules call instead of importing codelab.
 * Types only (`import type … from '@workbench-modules/codelab/contract'`); `.v1` only gains optional fields.
 */

export interface CodelabFrontendCapabilities {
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
