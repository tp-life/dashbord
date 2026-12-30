/**
 * 部署侧消费的项目协议。这里只声明实际需要的消息字段，避免发行版缺少项目模块时仍需其源码。
 * 插槽只提供导航、展示和用户触发的操作，不把项目记录保存为部署模块的数据。
 */
import type { ComponentType, ReactNode } from 'react'

/** 项目能力按稳定标识寻址。打开终端失败时由部署页面保留手动打开入口。 */
export interface ProjectActions {
  'projects.open_local.v1': {
    req: { project_id: string; kind: 'terminal'; path: string }
    res: { opened: boolean; opener_name?: string }
  }
}

/** projects.nav.sections 提供的挂载上下文。组件卸载时发布空值，宿主负责移除导航。 */
export interface ProjectsNavPayload {
  active: boolean
  navigate: (key: string, options?: { jump?: boolean }) => void
  openProject: (id: string, ref?: string) => void
  publish: (section: ProjectsNavSection | null) => void
}

/** 仅投影部署面板需要的项目字段。旧版本可能没有短名或简介，由适配器补为空串。 */
interface DeploymentTarget {
  project: { id: string; name: string; local_dir: string; updated_at?: string; slug?: string; description?: string }
  onChanged: () => void
  focusRef?: string
  focusSeq?: number
  isRemoteRef: boolean
  canCloneRemote: boolean
  onCloneForDeploy: () => void
  autoSetupSeq: number
}

/** 部署向宿主发布的导航与面板。导航键只在当前页面解析，不持久化组件、回调和运行统计。 */
export interface ProjectsNavSection {
  items: { id: string; label: string; icon?: ComponentType<{ className?: string }>; section?: string }[]
  owns: (key: string) => { nav: string; label: string } | null
  page: (key: string) => ReactNode
  actions: { id: string; label: string; title: string; icon: ComponentType<{ className?: string }>; run: () => void }[]
  footer: ReactNode
  refresh: () => void
  /** 本次成功取得完整实例列表才声明就绪，未提供时消费方须保留未知。 */
  projectStatsReady?: boolean
  projectStats: Map<string, { total: number; running: number; bad: number; stopped?: number; unknown?: number }>
  deployTab: (args: DeploymentTarget) => ReactNode
}
