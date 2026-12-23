import { Code2 } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const codelabMeta: WorkbenchModuleMeta = {
  id: 'codelab',
  title: '源码阅读',
  subtitle: '开源项目源码导读',
  icon: 'Code2',
  iconComponent: Code2,
  group: '学习',
  isNew: true,
  mergedInto: 'practice',
}
