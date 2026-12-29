import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { ProjectsNavPayload } from './projectPorts'

/** 本机服务向可选的项目侧栏贡献页面，模块缺席时不会加载本机运行面板。 */

const LocalNavSection = lazyComponent(() => import('./NavSection').then((m) => m.LocalNavSection))

let localCtx: WorkbenchModuleContext | null = null

/** 无参数，返回已绑定宿主或空值，卸载后不保留旧权限，无异常。 */
export function getLocalContext(): WorkbenchModuleContext | null {
  return localCtx
}

/** 接收宿主上下文 ctx（WorkbenchModuleContext），返回卸载函数，注册失败交由宿主隔离。 */
export function setupLocal(ctx: WorkbenchModuleContext): CleanupFn {
  localCtx = ctx
  const off = ctx.slots.contributePanel<ProjectsNavPayload>({
    id: 'local.nav',
    contributorId: 'local',
    target: 'projects.nav.sections',
    title: '本机',
    order: 20,
    render: LocalNavSection,
  })
  return () => {
    off()
    localCtx = null
  }
}
