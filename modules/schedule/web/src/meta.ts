import { CalendarDays } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const scheduleMeta: WorkbenchModuleMeta = {
  id: 'schedule',
  title: '日程',
  subtitle: 'GTD 待办、日程安排与到点提醒',
  icon: 'CalendarDays',
  iconComponent: CalendarDays,
  group: '效率',
}
