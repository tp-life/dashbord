import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * frp's pure-metadata frontend manifest (zero React/component imports).
 */
export const frpManifest: ModuleFrontendManifest = {
  id: 'frp',
  provides: [
    {
      id: 'frp.quick_expose.v1',
      title: '一键暴露本机端口到公网',
      description: '打开 FRP 快速暴露弹窗，通过已有 frps 为本机端口创建公网隧道',
    },
  ],
  consumes: [
    { id: 'deploy.open_hosts.v1', optional: true, layer: 'frontend', degradation: '无法从组网页面直接跳转到部署机器详情或新建机器' },
  ],
}
