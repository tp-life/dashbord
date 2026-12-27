import type { ModuleFrontendManifest } from '@workbench/sdk'

/**
 * 热点's pure-metadata frontend manifest (zero React/component imports).
 */
export const hotManifest: ModuleFrontendManifest = {
  id: 'hot',
  slots: [
    { id: 'hot.item.actions', kind: 'action', title: '热点详情动作', description: '热点详情底部由其他模块提供的操作（收藏、生成卡片等）' },
  ],
}
