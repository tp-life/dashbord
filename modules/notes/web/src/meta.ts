import { NotebookPen } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const notesMeta: WorkbenchModuleMeta = {
  id: 'notes',
  title: '笔记',
  subtitle: 'Markdown 笔记本',
  icon: 'NotebookPen',
  iconComponent: NotebookPen,
  group: '效率',
}
