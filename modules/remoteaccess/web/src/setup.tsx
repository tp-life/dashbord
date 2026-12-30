/** 远程访问的公开工作区插槽。延迟加载协议客户端，切页时保留会话和显示缓冲。 */
import { lazy, Suspense, useEffect, useState } from 'react'
import type { WorkbenchModuleUI } from '@workbench/sdk'
export { searchRemoteCommandsV1 } from './searchCommands'
export { CredentialChoicesV1 } from './credentialChoices'
import { authLostEvent } from './runtime'
import { consumePendingRAOpen, emitRAOpen, raApi } from './api'

const Terminal = lazy(() => import('./TerminalWorkspace').then((m) => ({ default: m.TerminalWorkspace })))
const Desktop = lazy(() => import('./DesktopWorkspace').then((m) => ({ default: m.DesktopWorkspace })))
const History = lazy(() => import('./HistoryView').then((m) => ({ default: m.HistoryView })))

/** 根据 tab（字符串）和 active（是否前台）显示工作区，返回组件。后台隐藏画布且不接收输入。 */
export function RemoteWorkspaces({ tab, active }: { tab: string; active: boolean }) {
  const desktop = active && tab === 'desktop'
  const terminal = active && tab === 'terminal'
  const [visited, setVisited] = useState({ desktop, terminal })
  useEffect(() => {
    if (desktop || terminal) setVisited((v) => ({ desktop: desktop || v.desktop, terminal: terminal || v.terminal }))
  }, [desktop, terminal])
  return (
    <>
      {(visited.desktop || desktop) && (
        <div hidden={!desktop} className="h-full min-h-0">
          <Suspense fallback="正在载入桌面…">
            <Desktop active={desktop} />
          </Suspense>
        </div>
      )}
      {(visited.terminal || terminal) && (
        <div hidden={!terminal} className="h-full min-h-0">
          <Suspense fallback="正在载入终端…">
            <Terminal active={terminal} />
          </Suspense>
        </div>
      )}
      {active && tab === 'history' && (
        <Suspense fallback="正在载入记录…">
          <History active />
        </Suspense>
      )}
    </>
  )
}

/** 组网宿主装配的第一版公开能力。设备详情和收藏写入由本模块维护，接口错误交给调用者显示。 */
export const remoteAccessV1 = {
  version: 1 as const,
  Workspace: RemoteWorkspaces,
  open: emitRAOpen,
  /**
   * 无参数，返回 Promise，仅包含当前网络节点及允许的动作。读取失败向调用者传递错误。
   * 节点键只在当前作用域内有效，不能借用另一网络中同名设备的档案和授权。
   */
  async list() {
    const { devices } = await raApi.listDevices()
    return {
      devices: (devices || []).filter((d) => d.in_current_scope && d.relay_authorized && d.identity?.target_kind === 'node')
        .map(({ id, identity, display_name, alias, favorite, available_actions }) => ({
          id, identity: { target_key: identity.target_key }, display_name, alias, favorite,
          available_actions: (available_actions || []).filter((action) => ['terminal', 'desktop', 'files'].includes(action)),
        })),
    }
  },
  /** 按稳定 id（字符串）更新 favorite（布尔值），返回异步写入结果，目标失效时拒绝。 */
  async favorite(id: string, favorite: boolean) {
    const dev = (await raApi.listDevices()).devices.find((d) => d.id === id)
    if (!dev?.in_current_scope || !dev.relay_authorized) throw new Error('目标已离开当前网络或授权已撤销')
    if (dev.favorite === favorite) return
    await raApi.updateDevice(id, {
      expected_version: dev.version,
      alias: dev.alias || '',
      favorite,
      sort_order: dev.sort_order,
      notes: dev.notes || '',
      subnet_cidr: dev.subnet_cidr || '',
      os_hint: dev.os || '',
    })
  },
}

/** 注册身份丢失时的意图清理，返回卸载函数。无外部参数或异常。 */
export const setupRemoteAccess: NonNullable<WorkbenchModuleUI['setup']> = () => {
  const clear = () => consumePendingRAOpen(['terminal', 'desktop', 'files'])
  const event = authLostEvent()
  window.addEventListener(event, clear)
  return () => window.removeEventListener(event, clear)
}
