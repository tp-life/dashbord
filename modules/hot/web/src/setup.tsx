import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { hotManifest } from './manifest'

/** 热点's frontend registration: the slot other modules add item actions to (收藏, 生成卡片). */
export function setupHot(ctx: WorkbenchModuleContext): CleanupFn {
  const cleanups = (hotManifest.slots || []).map((s) => ctx.slots.declareSlot(s))
  return () => cleanups.forEach((fn) => fn())
}
