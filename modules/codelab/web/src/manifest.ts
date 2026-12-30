import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 源码阅读's pure-metadata frontend manifest (zero React/component imports).
 */
export const codelabManifest: ModuleFrontendManifest = {
  id: 'codelab',
  provides: [
    { id: 'codelab.open_project_file.v1', title: '定位项目源码', description: '核对已导入的本机项目、提交和文件，在源码阅读器定位到指定行' },
    { id: 'codelab.add_repo.v1', title: '添加源码阅读仓库', description: '向源码阅读添加远程仓库并在需要时后台克隆' },
    { id: 'codelab.list_repos.v1', title: '列出源码阅读仓库', description: '返回源码阅读中的仓库列表、阅读进度与下一步导读步骤' },
  ],
  slots: [
    { id: 'codelab.diagram.renderers', kind: 'panel', title: 'Mermaid 渲染', description: '源码架构地图等处的 Mermaid 图（由笔记等模块提供渲染器）' },
  ],
  contributes: [
    { id: 'codelab.repos', target: 'practice.codelab.views', kind: 'panel', title: '源码仓库' },
    { id: 'codelab.recommended', target: 'practice.codelab.views', kind: 'panel', title: '推荐仓库' },
    { id: 'codelab.reader', target: 'practice.codelab.views', kind: 'panel', title: '源码阅读' },
  ],
  consumes: [
    { id: 'devtools.import_routes.v1', optional: true, layer: 'frontend', degradation: '隐藏导入 HTTP 路由入口' },
    { id: 'practice.generate_cards.v1', optional: true, layer: 'frontend', degradation: '隐藏从源码导读内容生成知识卡片入口' },
  ],
}
