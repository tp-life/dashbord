import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 行情's pure-metadata frontend manifest (zero React/component imports).
 */
export const marketManifest: ModuleFrontendManifest = {
  id: 'market',
  contributes: [
    { id: 'market.note-block', target: 'notes.content.block', kind: 'block', title: '行情卡片', description: '在笔记正文中嵌入资产实时报价与走势图' },
    { id: 'market.embed', target: 'notes.editor.slash', kind: 'slash-command', title: '行情走势', description: '引用某个资产的实时价格与走势图' },
  ],
  consumes: [
    { id: 'notes.open.v1', optional: true, layer: 'frontend', degradation: '点击已关联笔记无法跳转打开对应笔记' },
  ],
}
