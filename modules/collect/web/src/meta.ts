import { Bookmark } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const collectMeta: WorkbenchModuleMeta = {
  id: 'collect',
  title: '收藏',
  subtitle: '链接、摘抄、视频、音频与文件',
  icon: 'Bookmark',
  iconComponent: Bookmark,
  group: '效率',
  isNew: true,
}
