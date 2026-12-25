import { Images } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const assetsMeta: WorkbenchModuleMeta = {
  id: 'assets',
  title: '素材',
  subtitle: '多 OSS 与本机多媒体素材中心（图片、视频、音频）',
  icon: 'Images',
  iconComponent: Images,
  group: '效率',
  isNew: true,
}
