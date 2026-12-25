import { devtoolsMeta } from './meta'
import type { WorkbenchModuleUI } from '@workbench/sdk'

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
  ...devtoolsMeta,
  lazyPage: () => import('./DevtoolsWorkbenchPage'),
}

export default devtoolsWorkbenchModule
