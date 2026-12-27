import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 本机服务's pure-metadata frontend manifest (zero React/component imports).
 */
export const localManifest: ModuleFrontendManifest = {
  id: 'local',
  contributes: [
    {
      id: 'local.nav',
      target: 'projects.nav.sections',
      kind: 'panel',
      title: '本机',
      description: '在项目侧栏注入本机服务与项目本机运行视图',
    },
  ],
  consumes: [
    { id: 'frp.quick_expose.v1', optional: true, layer: 'frontend', degradation: '隐藏本机端口一键通过 FRP 暴露到公网的入口' },
    { id: 'projects.list_scripts.v1', optional: true, layer: 'frontend', degradation: '本机运行弹窗无法读取项目启动脚本列表' },
  ],
}
