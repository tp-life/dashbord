import { Terminal } from 'lucide-react'
import type { WorkbenchModuleUI } from '@workbench/sdk'

export { configureDevtoolsRuntime, bindDevtoolsContext, dispatchDevtoolsLiveEvent } from './runtime'
export type { DevtoolsHostRuntime } from './runtime'
export { DevtoolsModule } from './DevtoolsModule'
export { devtoolsApi, errText } from './api'
export type {
  DevtoolsKV,
  DevtoolsAuth,
  DevtoolsWS,
  DevtoolsWSMessage,
  DevtoolsRequest,
  DevtoolsCollection,
  DevtoolsFolder,
  DevtoolsEnv,
  DevtoolsVar,
  DevtoolsHistoryEntry,
  SendResponse,
  SSEEvent,
  StreamLine,
  WSEvent,
  WSFormat,
  ImportSummary,
  Workspace,
} from './api'

export const devtoolsWorkbenchModule: WorkbenchModuleUI = {
  id: 'devtools',
  title: '开发',
  icon: 'Terminal',
  iconComponent: Terminal,
  lazyPage: () => import('./DevtoolsWorkbenchPage'),
  commands: [
    {
      id: 'devtools.open',
      title: '打开接口调试',
      sub: 'HTTP / SSE / WebSocket 接口调试与集合管理',
      run: (ctx) => ctx.navigate({ module: 'devtools' }),
    },
  ],
}

export default devtoolsWorkbenchModule
