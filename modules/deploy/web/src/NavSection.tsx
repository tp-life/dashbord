/** 部署导航只经宿主插槽发布公开入口、汇总统计及延迟渲染回调，不对外传递实例对象。 */
import { useCallback, useLayoutEffect } from 'react'
import { Zap } from 'lucide-react'
import type { PanelRenderProps } from '@workbench/sdk'
import type { ProjectsNavPayload, ProjectsNavSection } from './projectPorts'
import { useDeployController, type DeployTab } from './DeployModule'

/** 保留原有部署书签。研发概览由项目模块自己提供，不占用这些历史键。 */
const DEPLOY_KEYS: Record<string, DeployTab> = {
  overview: 'overview',
  deployments: 'deployments',
  hosts: 'hosts',
  init: 'init',
  cloudflare: 'cloudflare',
}

/** 接收部署页签名（string），返回兼容旧版的导航键，空值进入部署概览，无异常。 */
function deployKey(tab: string): string {
  return tab === 'projects' ? 'services' : tab || 'overview'
}

/**
 * 接收项目导航插槽的渲染参数，发布部署操作，页面激活时返回弹窗节点，其余时间返回空值。
 * 载入异常由宿主插槽隔离。卸载时撤销贡献，避免保留已停用模块的回调。
 */
export function DeployNavSection({ payload }: PanelRenderProps<ProjectsNavPayload>) {
  const { navigate, openProject, publish, active } = payload
  const ctl = useDeployController(
    useCallback((t: DeployTab) => navigate(deployKey(t)), [navigate]),
    useCallback((id: string, ref: string) => openProject(id, ref || undefined), [openProject]),
  )
  const section: ProjectsNavSection = {
    items: ctl.navItems.map((it) => ({ ...it, id: deployKey(it.id), section: it.id === 'overview' ? '运维' : it.section })),
    owns: (key) => {
      const tab = DEPLOY_KEYS[key]
      if (!Object.hasOwn(DEPLOY_KEYS, key)) return null
      return { nav: key, label: ctl.navItems.find((it) => it.id === tab)?.label || '部署' }
    },
    page: (key) => (Object.hasOwn(DEPLOY_KEYS, key) ? ctl.page(DEPLOY_KEYS[key]) : null),
    actions: [{ id: 'deploy.quick', label: '快速部署', title: '一键部署本地二进制 / dist 目录 / Docker 到服务器', icon: Zap, run: ctl.openQuickDeploy }],
    footer: ctl.footerExtra,
    refresh: ctl.refresh,
    // 授权变化或断线时不再发布旧统计，避免把上一份实例状态当成最新状态。
    projectStatsReady: ctl.instanceStatsReady,
    projectStats: ctl.instanceStatsReady ? ctl.instanceStats : new Map(),
    deployTab: (a) =>
      ctl.renderProjectDeploy({
        id: a.project.id,
        name: a.project.name,
        local_dir: a.project.local_dir,
        updated_at: a.project.updated_at,
        slug: a.project.slug ?? '',
        description: a.project.description ?? '',
      }, a.onChanged, a.focusRef, a.focusSeq, {
        isRemoteRef: a.isRemoteRef,
        canCloneRemote: a.canCloneRemote,
        onCloneForDeploy: a.onCloneForDeploy,
        autoSetupSeq: a.autoSetupSeq,
      }),
  }
  // 每次渲染后刷新回调闭包，避免用户操作沿用上次选中的实例。
  useLayoutEffect(() => publish(section))
  useLayoutEffect(() => () => publish(null), [publish])
  return active ? <>{ctl.overlays}</> : null
}
