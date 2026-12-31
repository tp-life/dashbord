import { configureFeatures, configureHostUI, configureMedia, configureRouting, configureShellHost } from '@workbench/shell'
import { installConnectorFetchMux } from './connectorFetchMux'
import { reviewedShellApi } from './restoreReview'
import { BUILTIN_BY_ID } from './builtinModules'
import { flagshipRouting } from './routing'
import { isDesktop } from './desktop'

// Multiplex connector SSE streams and coalesce burst connector GETs before any plugin mounts,
// preventing multiple Home plugin widgets from exhausting the browser's 6 HTTP/1.1 connections.
installConnectorFetchMux()

/** 在其他模块加载前装配旗舰服务。内核的恢复调用通过宿主协议复核，其他 API 使用原有实现。 */
configureShellHost({ keyPrefix: 'dashbord', api: reviewedShellApi, isDesktop })
configureRouting(flagshipRouting)
configureFeatures({
  defaultEnabled: (id) => {
    const def = BUILTIN_BY_ID[id]
    return def ? def.locked || def.defaultEnabled : undefined
  },
})
// The confirm dialog shows the active 风险提示 of the action's scene (deploy, git_push, …).
configureHostUI({ sceneWarnings: (scene) => import('@workbench-modules/warnings/api').then((m) => m.warningsApi.list({ status: 'active', scene })) })
// Audio tracks of 阅读 articles open their article.
configureMedia({ articleHref: (id) => `#rss/all/${id}` })
