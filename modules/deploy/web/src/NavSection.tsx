import { useCallback, useLayoutEffect } from 'react'
import { Zap } from 'lucide-react'
import type { PanelRenderProps } from '@workbench/sdk'
import type { ProjectsNavPayload, ProjectsNavSection } from '@workbench-modules/projects/contract'
import { useDeployController, type DeployTab } from './DeployModule'
import type { ProjectBasics } from './components/ProjectDeployPanel'

/** 项目 page keys of the deploy pages → deploy tabs. */
const DEPLOY_KEYS: Record<string, DeployTab> = {
  overview: 'overview',
  deployments: 'deployments',
  hosts: 'hosts',
  init: 'init',
  cloudflare: 'cloudflare',
}

/** The 项目 page key of a deploy tab (the old 部署 · 项目 tab is 项目's 服务 list). */
function deployKey(tab: string): string {
  return tab === 'projects' ? 'services' : tab || 'overview'
}

/**
 * 部署 as a section of 项目's sidebar (projects.nav.sections): runs the deploy controller (state, live
 * updates, ⌘K commands) for as long as the projects page is mounted, publishes its entries, pages and
 * per-project 部署 tab, and renders its dialogs while the page shows.
 */
export function DeployNavSection({ payload }: PanelRenderProps<ProjectsNavPayload>) {
  const { navigate, openProject, publish, active } = payload
  const ctl = useDeployController(
    useCallback((t: DeployTab) => navigate(deployKey(t)), [navigate]),
    useCallback((id: string, ref: string) => openProject(id, ref || undefined), [openProject]),
  )
  const section: ProjectsNavSection = {
    items: ctl.navItems.map((it) => ({ ...it, id: deployKey(it.id), place: it.id === 'overview' ? 'lead' : undefined })),
    owns: (key) => {
      const tab = DEPLOY_KEYS[key]
      if (!tab) return null
      return { nav: key, label: ctl.navItems.find((it) => it.id === tab)?.label || '部署' }
    },
    page: (key) => (DEPLOY_KEYS[key] ? ctl.page(DEPLOY_KEYS[key]) : null),
    actions: [{ id: 'deploy.quick', label: '快速部署', title: '一键部署本地二进制 / dist 目录 / Docker 到服务器', icon: Zap, run: ctl.openQuickDeploy }],
    footer: ctl.footerExtra,
    refresh: ctl.refresh,
    projectStats: ctl.instanceStats,
    deployTab: (a) =>
      ctl.renderProjectDeploy(a.project as unknown as ProjectBasics, a.onChanged, a.focusRef, a.focusSeq, {
        isRemoteRef: a.isRemoteRef,
        canCloneRemote: a.canCloneRemote,
        onCloneForDeploy: a.onCloneForDeploy,
        autoSetupSeq: a.autoSetupSeq,
      }),
  }
  // Republished on every render: projects reads the latest entries, pages and callbacks.
  useLayoutEffect(() => publish(section))
  useLayoutEffect(() => () => publish(null), [publish])
  return active ? <>{ctl.overlays}</> : null
}
