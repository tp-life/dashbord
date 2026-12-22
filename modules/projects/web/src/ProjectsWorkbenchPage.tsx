import type { WorkbenchPageProps } from '@workbench/sdk'
import { ProjectsModule } from './ProjectsModule'

export default function ProjectsWorkbenchPage({ active = true }: WorkbenchPageProps) {
  return <ProjectsModule active={active} />
}
