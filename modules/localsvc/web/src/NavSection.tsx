import { useCallback, useLayoutEffect } from 'react'
import type { PanelRenderProps } from '@workbench/sdk'
import type { ProjectsNavPayload, ProjectsNavSection } from '@workbench-modules/projects/contract'
import { LOCAL_KEYS, useLocalController, type LocalTab } from './LocalModule'
import { LocalRunCard } from './LocalRunCard'

/** The 项目 page key of a 本机 tab ("#local/services" → "local-services"). */
function localKey(tab: LocalTab): string {
  return tab === 'services' || tab === 'settings' ? 'local-' + tab : 'local'
}

/**
 * 本机服务 as a section of 项目's sidebar (projects.nav.sections): the 本机 pages (after 机器) and a
 * project's 本机运行 (its services, the run dialog and the overview card).
 */
export function LocalNavSection({ payload }: PanelRenderProps<ProjectsNavPayload>) {
  const { active, selected, projectSelected, projects, navigate, openProject, publish } = payload
  const ctl = useLocalController({
    // 本机 pages and project pages (本机运行 card) show local services.
    visible: active && (!!LOCAL_KEYS[selected] || projectSelected),
    // Moving between 本机's own tabs is not a jump.
    navigate: useCallback((t: LocalTab) => navigate(localKey(t), { jump: false }), [navigate]),
    projectName: useCallback((id: string) => projects.find((p) => p.id === id)?.name, [projects]),
    openProject: useCallback((id: string) => openProject(id), [openProject]),
  })
  const section: ProjectsNavSection = {
    items: [{ ...ctl.navItem, after: 'hosts' }],
    owns: (key) => (LOCAL_KEYS[key] ? { nav: 'local', label: '本机' } : null),
    page: (key) => (LOCAL_KEYS[key] ? ctl.page(LOCAL_KEYS[key]) : null),
    localRuntime: (project) => {
      const services = ctl.services.filter((s) => s.project_id === project.id)
      if (!project.local_dir && services.length === 0) return undefined
      const local = {
        services,
        loaded: ctl.loaded,
        actions: ctl.actions,
        openRun: (script?: { name: string; command: string; dir: string } | null) => ctl.openProjectRun({ id: project.id, name: project.name, local_dir: project.local_dir }, script),
      }
      return { services, loaded: local.loaded, openRun: local.openRun, card: <LocalRunCard local={local} /> }
    },
  }
  useLayoutEffect(() => publish(section))
  useLayoutEffect(() => () => publish(null), [publish])
  return active ? <>{ctl.overlays}</> : null
}
