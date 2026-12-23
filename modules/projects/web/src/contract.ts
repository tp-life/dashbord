/*
 * 项目's frontend contract (docs/plans/service-registry-architecture.md Phase 3C/3D): the slots other
 * modules contribute panels to, and the capabilities they call instead of importing projects' code.
 * Types only: other modules import it with `import type … from '@workbench-modules/projects/contract'`.
 * `.v1` payloads only ever gain optional fields.
 */

/** Slots projects declares (all `panel` slots: contributions render React sections). */
export type ProjectsSlotId =
  /** Cards in a project's overview grid (e.g. 日程's 近期安排). */
  | 'projects.overview.sections'
  /** Full-width panels below a project's overview (e.g. 素材). */
  | 'projects.detail.panels'
  /** Sections under a project's plan board (e.g. 日程's linked personal todos). */
  | 'projects.plan.sections'

/** Payload of projects' panel slots: the open project. */
export interface ProjectPanelPayload {
  projectId: string
  projectName: string
  /** The project's kind ('dev' | 'deploy' | …). */
  kind: string
  /** The project's main note ('' when none). */
  noteId: string
  /** Switches the project page to one of its tabs ('plan', 'deploy', …). */
  openTab: (tab: string) => void
}

/** A remote repository to add as a reference project (GitHub stars and the like). */
export interface RemoteProjectItem {
  name: string
  repo_url: string
  github_repo: string
  default_branch: string
  description: string
}

/** The project fields the clone dialog and README renderer need. */
export interface ProjectRepoInfo {
  id: string
  name?: string
  github_repo: string
  repo_remote: string
  default_branch: string
}

/** A remote README as GitHub serves it. */
export interface RemoteReadme {
  exists: true
  source: 'remote'
  format: 'markdown'
  path: string
  content: string
  raw_base_url: string
}

/** Frontend capabilities projects provides (ctx.capabilities.call). */
export interface ProjectsFrontendCapabilities {
  /** Adds remote repositories as reference projects. */
  'projects.import_remote.v1': {
    req: { mode: 'reference'; items: RemoteProjectItem[] }
    res: { results?: { project?: ProjectRepoInfo & Record<string, unknown>; error?: string }[]; errors?: { error?: string }[] }
  }
  /** Opens the clone dialog for a reference project; resolves once it closes. */
  'projects.open_clone_dialog.v1': { req: { project: ProjectRepoInfo & Record<string, unknown> }; res: { cloned: boolean } }
  /** README Markdown to sanitized HTML with heading anchors and links / images resolved against the repo. */
  'projects.render_readme.v1': { req: { repo: ProjectRepoInfo; readme: RemoteReadme }; res: { html: string } }
}

export type ProjectsFrontendCapabilityId = keyof ProjectsFrontendCapabilities
