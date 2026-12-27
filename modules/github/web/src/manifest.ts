import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * GitHub's pure-metadata frontend manifest (zero React/component imports).
 */
export const githubManifest: ModuleFrontendManifest = {
  id: 'github',
  consumes: [
    { id: 'codelab.add_repo.v1', optional: true, layer: 'frontend', degradation: 'Star 列表隐藏「加入源码阅读」操作' },
    { id: 'projects.import_remote.v1', optional: true, layer: 'frontend', degradation: 'Star 列表隐藏「导入为项目」操作' },
    { id: 'projects.open_clone_dialog.v1', optional: true, layer: 'frontend', degradation: '导入项目后不自动弹出本地克隆对话框' },
    { id: 'projects.render_readme.v1', optional: true, layer: 'frontend', degradation: 'Star 仓库详情降级为纯文本展示 README' },
  ],
}
