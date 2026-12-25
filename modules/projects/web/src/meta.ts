import { FolderGit2 } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const projectsMeta: WorkbenchModuleMeta = {
  id: 'projects',
  title: '项目',
  subtitle: '代码仓库、部署实例、机器与本机服务',
  icon: 'FolderGit2',
  iconComponent: FolderGit2,
  group: '工作',
}
