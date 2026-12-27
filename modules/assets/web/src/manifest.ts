import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 素材中心's pure-metadata frontend manifest (zero React/component imports).
 */
export const assetsManifest: ModuleFrontendManifest = {
  id: 'assets',
  provides: [
    { id: 'assets.list_sources.v1', title: '查询可用素材存储源', description: '返回素材中心的 OSS 与本机存储源列表供笔记图床设置等模块选择' },
    { id: 'assets.save_from_collect.v1', title: '从收藏条目转存到素材中心', description: '弹出转存对话框将收藏中的媒体文件导入指定素材源' },
  ],
  contributes: [
    { id: 'assets.project-assets', target: 'projects.detail.panels', kind: 'panel', title: '素材' },
    { id: 'assets.insert', target: 'notes.editor.slash', kind: 'slash-command', title: '素材中心', description: '从素材中心挑选图片、视频或音频插入（支持 CDN 预设）' },
  ],
}
