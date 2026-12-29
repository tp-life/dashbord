import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 部署's pure-metadata frontend manifest (zero React/component imports).
 */
export const deployManifest: ModuleFrontendManifest = {
  id: 'deploy',
  provides: [
    {
      id: 'deploy.pick_path.v1',
      title: '选择本机目录或文件',
      description: '打开服务端文件系统选择器并返回所选路径（用于无桌面原生文件对话框的服务器模式）',
    },
    {
      id: 'deploy.open_service_editor.v1',
      title: '打开新建服务弹窗',
      description: '弹出新建部署服务向导（Docker 镜像、接管已有服务等）并返回创建后的项目 ID',
    },
    {
      id: 'deploy.open_hosts.v1',
      title: '打开部署机器管理',
      description: '跳转到项目 › 机器页面并执行查看、新建或安装 frps/frpc 等请求',
    },
    {
      id: 'deploy.show_host.v1',
      title: '定位指定部署机器',
      description: '在项目 › 机器中定位目标主机（本机则跳转到本机服务模块）',
    },
  ],
  contributes: [
    {
      id: 'deploy.nav',
      target: 'projects.nav.sections',
      kind: 'panel',
      title: '部署',
      description: '在项目侧栏注入部署概览、部署实例、机器、初始化脚本与 DNS 视图',
    },
  ],
  consumes: [
    { id: 'projects.list_deployment_configs.v1', optional: true, layer: 'frontend', degradation: '保留实例和主机信息，提示项目配置不可用' },
    { id: 'projects.save_deployment_config.v1', optional: true, layer: 'frontend', degradation: '无法创建或修改服务配置，保留当前草稿' },
    { id: 'projects.open_local.v1', optional: true, layer: 'frontend', degradation: '无法从本机部署实例一键打开终端目录' },
  ],
}
