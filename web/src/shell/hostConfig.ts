import { configureFeatures, configureHostUI, configureMedia, configureRouting, configureShellHost } from '@workbench/shell'
import { warningsApi } from '@workbench-modules/warnings/api'
import { api } from '../api'
import { BUILTIN_BY_ID } from './builtinModules'
import { flagshipRouting } from './routing'
import { isDesktop } from './desktop'

/*
 * Configures the kernel shell services for the flagship (docs/plans/shell-convergence.md C3).
 * main.tsx imports this module first: ES modules evaluate in import order, so every later module
 * already sees the "dashbord" key prefix, the flagship API client and the routing aliases.
 */

configureShellHost({ keyPrefix: 'dashbord', api, isDesktop })
configureRouting(flagshipRouting)
configureFeatures({
  defaultEnabled: (id) => {
    const def = BUILTIN_BY_ID[id]
    return def ? def.locked || def.defaultEnabled : undefined
  },
})
// The confirm dialog shows the active 风险提示 of the action's scene (deploy, git_push, …).
configureHostUI({ sceneWarnings: (scene) => warningsApi.list({ status: 'active', scene }) })
// Audio tracks of 阅读 articles open their article.
configureMedia({ articleHref: (id) => `#rss/all/${id}` })
