/*
 * 项目's frontend contract (docs/plans/service-registry-architecture.md Phase 3C/3D): the slots other
 * modules contribute panels to, and the capabilities they call instead of importing projects' code.
 * Types only: other modules import it with `import type … from '@workbench-modules/projects/contract'`.
 * `.v1` payloads only ever gain optional fields.
 */

import type { ComponentType, ReactNode } from 'react'

/** Slots projects declares (all `panel` slots: contributions render React components). */
export type ProjectsSlotId =
  /** Sidebar sections with pages of their own (部署's 概览/机器/…, 本机): see ProjectsNavPayload. */
  | 'projects.nav.sections'
  /** Sections of the 概览 page (projects' own 开发概览; payload ProjectsOverviewPayload). */
  | 'projects.overview.sections'
  /** Cards in a project's overview column (日程's 近期安排, 本机运行…). */
  | 'projects.detail.cards'
  /** Full-width panels below a project's overview (e.g. 素材). */
  | 'projects.detail.panels'
  /** Sections under a project's plan board (e.g. 日程's linked personal todos). */
  | 'projects.plan.sections'

/** Payload of projects' detail / plan slots: the open project. */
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

/** Payload of `projects.overview.sections`. */
export interface ProjectsOverviewPayload {
  openProject: (id: string) => void
  /** Opens 全部项目. */
  openProjects: () => void
}

/** The project record contributions get (projects' HubProject; extra fields pass through). */
export interface ProjectRecord {
  id: string
  name: string
  kind?: string
  local_dir: string
  [field: string]: unknown
}

/** A sidebar entry of a nav section; `id` is the page key the entry opens. */
export interface ProjectsNavItem {
  id: string
  label: string
  icon?: ComponentType<{ className?: string }>
  section?: string
  badge?: number | string
  alert?: boolean
  pulse?: boolean
  dot?: boolean
  /** 'lead' entries come before 全部项目 (概览); the others follow the project lists. */
  place?: 'lead'
  /** Placed right after this entry (another section's id), e.g. 本机 after 机器. */
  after?: string
}

/** A sidebar button above the nav (e.g. 快速部署). */
export interface ProjectsNavAction {
  id: string
  label: string
  title?: string
  icon?: ComponentType<{ className?: string }>
  run: () => void
}

/** Per-project instance counts shown in 全部项目. */
export interface ProjectRunStats {
  total: number
  running: number
  bad: number
}

/** What 部署 adds to a project's 部署 tab. */
export interface ProjectDeployTabArgs {
  project: ProjectRecord
  /** The project or its deployments changed (projects reloads its list). */
  onChanged: () => void
  /** "deploy" / "deploy:<deploymentId>" when the tab was opened for a reference. */
  focusRef?: string
  focusSeq?: number
  isRemoteRef: boolean
  canCloneRemote: boolean
  onCloneForDeploy: () => void
  autoSetupSeq: number
}

/** A script a project can run locally (projects' scripts list). */
export interface ProjectRunScript {
  name: string
  command: string
  /** Repository-relative working directory. */
  dir: string
}

/** A project's 本机运行: its services in 本机服务. */
export interface ProjectLocalRuntime {
  services: { name: string; status: { state: string } }[]
  loaded: boolean
  /** Opens the dialog that runs a command of the project as a local service. */
  openRun: (script?: ProjectRunScript | null) => void
  /** The 本机运行 card for the project overview. */
  card: ReactNode
}

/**
 * What a `projects.nav.sections` contribution publishes (payload.publish) each time it renders.
 * The contribution's component holds the section's state; projects reads the latest published
 * value, so functions here may close over fresh state.
 */
export interface ProjectsNavSection {
  items: ProjectsNavItem[]
  /** Whether a page key belongs to this section: the nav entry to highlight and a label for 返回. */
  owns: (key: string) => { nav: string; label: string } | null
  page: (key: string) => ReactNode
  actions?: ProjectsNavAction[]
  footer?: ReactNode
  /** Projects changed (imported, removed, edited): reload what depends on them. */
  refresh?: () => void
  projectStats?: Map<string, ProjectRunStats>
  /** The body of a project's 部署 tab. */
  deployTab?: (args: ProjectDeployTabArgs) => ReactNode
  /** The project's local services (undefined: the section has nothing for it). */
  localRuntime?: (project: ProjectRecord) => ProjectLocalRuntime | undefined
}

/** Payload of `projects.nav.sections`. */
export interface ProjectsNavPayload {
  /** The projects page is showing. */
  active: boolean
  /** The selected page key (a project id, 'all', or a section's key). */
  selected: string
  /** The selection is a project. */
  projectSelected: boolean
  projects: ProjectRecord[]
  /**
   * Opens a page key of the section. `jump: false` for moves between the section's own pages, which
   * do not set a 返回 target.
   */
  navigate: (key: string, opts?: { jump?: boolean }) => void
  /** Opens a project; ref selects a part of it ("deploy", "deploy:<id>", "task:<id>"…). */
  openProject: (id: string, ref?: string) => void
  /** Called by the contribution with its current section (null: nothing to show). */
  publish: (section: ProjectsNavSection | null) => void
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
  /**
   * Opens a project directory (or a path in it) with a configured opener: by id, or the first of a kind
   * ('terminal', 'editor'…). opened false when there is no such opener.
   */
  'projects.open_local.v1': { req: { project_id: string; opener?: string; kind?: string; path?: string }; res: { opened: boolean; opener_name?: string } }
  /** Marks a project deployable (its kind becomes 'deploy'), e.g. once 部署 starts tracking it. */
  'projects.mark_deployable.v1': { req: { project_id: string }; res: Record<string, never> }
  /** A project's runnable scripts and suggested run targets. */
  'projects.list_scripts.v1': {
    req: { project_id: string }
    res: {
      scripts: (ProjectRunScript & { id: string; source: string; long: boolean; pinned?: boolean; has_env?: boolean })[]
      run_targets: { label: string; build: string; command: string; dir: string; note?: string }[]
    }
  }
  /** Opens projects' task editor for a task; resolves once it closes. */
  'projects.open_task_editor.v1': { req: { project_id: string; project_name?: string; task: Record<string, unknown> }; res: { saved: boolean } }
}

export type ProjectsFrontendCapabilityId = keyof ProjectsFrontendCapabilities
