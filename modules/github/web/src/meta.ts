import { Github } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const githubMeta: WorkbenchModuleMeta = {
  id: 'github',
  title: 'GitHub',
  subtitle: 'Star 仓库整理与 GitHub 动态',
  icon: 'Github',
  iconComponent: Github,
  group: '信息',
  isNew: true,
}
