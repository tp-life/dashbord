import { GraduationCap } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const practiceMeta: WorkbenchModuleMeta = {
  id: 'practice',
  title: '学习',
  subtitle: '刷题、源码阅读、知识卡片与复习',
  icon: 'GraduationCap',
  iconComponent: GraduationCap,
  group: '学习',
  isNew: true,
}
