import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import type { HotSlotId } from './contract'

const SLOTS: { id: HotSlotId; kind: 'action'; title: string; description: string }[] = [
  { id: 'hot.item.actions', kind: 'action', title: '热点详情动作', description: '热点详情底部由其他模块提供的操作（收藏、生成卡片等）' },
]

/** 热点's frontend registration: the slot other modules add item actions to (收藏, 生成卡片). */
export function setupHot(ctx: WorkbenchModuleContext): CleanupFn {
  const cleanups = SLOTS.map((s) => ctx.slots.declareSlot(s))
  return () => cleanups.forEach((fn) => fn())
}
