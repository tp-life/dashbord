import { Terminal } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const devtoolsMeta: WorkbenchModuleMeta = {
  id: 'devtools',
  title: '开发',
  subtitle: 'HTTP、WebSocket 与流式接口调试',
  icon: 'Terminal',
  iconComponent: Terminal,
  group: '工作',
  isNew: true,
}
