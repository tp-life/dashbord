import type { ModuleFrontendManifest } from '@workbench/sdk'

/** 远程访问模块纯前端清单（仅允许 import type，不得包含运行时组件导入）。 */
export const remoteAccessManifest: ModuleFrontendManifest = {
  id: 'remote_access',
  provides: [],
}
