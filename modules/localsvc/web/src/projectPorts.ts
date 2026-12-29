/** 本机服务只解析项目导航、脚本和运行建议所需字段。按公开协议定义本地消息，不持久化项目快照。 */
import type { ReactNode } from 'react'
import type { LocalController } from './LocalModule'
import type { RunProject, RunScript } from './components/ProjectRunModal'

/** 项目侧栏当前选择以及由宿主提供的导航与发布回调，卸载时用空值撤回贡献。 */
export interface ProjectsNavPayload {
  active: boolean
  selected: string
  projectSelected: boolean
  projects: { id: string; name: string }[]
  navigate: (key: string, options?: { jump?: boolean }) => void
  openProject: (id: string) => void
  publish: (section: ProjectsNavSection | null) => void
}

/** 只发布本机服务负责的页面和运行卡片，服务实例只由本机控制器更新。 */
export interface ProjectsNavSection {
  items: (LocalController['navItem'] & { after: string })[]
  owns: (key: string) => { nav: string; label: string } | null
  page: (key: string) => ReactNode
  localRuntime: (project: RunProject) => {
    services: LocalController['services']
    loaded: boolean
    openRun: (script?: RunScript | null) => void
    card: ReactNode
  } | undefined
}

/** 列出脚本只消费命令和相对目录，不读取项目环境变量。 */
export interface ListScripts {
  req: { project_id: string }
  res: {
    scripts: (RunScript & { id: string; long: boolean })[]
    run_targets: { label: string; build: string; command: string; dir: string; note?: string }[]
  }
}
