import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 学习's pure-metadata frontend manifest (zero React/component imports).
 */
export const practiceManifest: ModuleFrontendManifest = {
  id: 'practice',
  provides: [
    { id: 'practice.generate_cards.v1', title: '生成知识卡片', description: '打开 AI 知识卡片生成弹窗，将文本提炼为 SM-2 复习卡片' },
  ],
  slots: [
    { id: 'practice.codelab.views', kind: 'panel', title: '源码视图', description: '学习 › 源码中由源码阅读模块提供的仓库、推荐与阅读视图' },
  ],
  contributes: [
    { id: 'practice.cards', target: 'notes.editor.slash', kind: 'slash-command', title: '生成知识卡片', description: '用 AI 从当前内容提炼候选复习卡片' },
    { id: 'practice.cards', target: 'notes.page.menu', kind: 'action', title: '生成知识卡片' },
    { id: 'practice.hot-cards', target: 'hot.item.actions', kind: 'action', title: '生成卡片' },
  ],
  consumes: [
    { id: 'codelab.list_repos.v1', optional: true, layer: 'frontend', degradation: '学习首页不展示源码阅读继续阅读列表' },
  ],
}
