import type { WorkbenchPageProps } from '@workbench/sdk'
import { HotModule } from './HotModule'

export default function HotWorkbenchPage({ active = true }: WorkbenchPageProps) {
  return <HotModule active={active} />
}
