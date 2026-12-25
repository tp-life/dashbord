import { Rss } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const rssMeta: WorkbenchModuleMeta = {
  id: 'rss',
  title: '阅读',
  subtitle: 'RSS 订阅、乔木精选与视频笔记',
  icon: 'Rss',
  iconComponent: Rss,
  group: '信息',
}
