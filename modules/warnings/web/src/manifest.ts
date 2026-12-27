import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 自我警示's pure-metadata frontend manifest (zero React/component imports).
 */
export const warningsManifest: ModuleFrontendManifest = {
  id: 'warnings',
  contributes: [
    { id: 'warnings.note-block', target: 'notes.content.block', kind: 'block', title: '自我警示卡片', description: '在笔记正文中嵌入实时自我警示卡片' },
    { id: 'warnings.create', target: 'notes.editor.slash', kind: 'slash-command', title: '警示', description: '创建一条自我警示并嵌入警示块（同步显示到首页）' },
  ],
}
