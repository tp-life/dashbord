/*
 * 源码's frontend contract (Phase 3C): capabilities other modules call instead of importing codelab.
 * Types only (`import type … from '@workbench-modules/codelab/contract'`); `.v1` only gains optional fields.
 */

export interface CodelabFrontendCapabilities {
  /** Adds a remote repository to 源码阅读 (cloned in the background when auto_clone). */
  'codelab.add_repo.v1': { req: { remote_url: string; auto_clone?: boolean }; res: { existed: boolean; repo_id: string } }
}
