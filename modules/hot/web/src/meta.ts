import { Flame } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const hotMeta: WorkbenchModuleMeta = {
  id: 'hot',
  title: '热点',
  subtitle: '多平台热榜、趋势与 AI 解读',
  icon: 'Flame',
  iconComponent: Flame,
  group: '信息',
  isNew: true,
}
