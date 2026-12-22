import type { WorkbenchPageProps } from '@workbench/sdk'
import { DevtoolsModule } from './DevtoolsModule'

export default function DevtoolsWorkbenchPage({ active = true }: WorkbenchPageProps) {
  return <DevtoolsModule active={active} />
}
