import type { WorkbenchPageProps } from '@workbench/sdk'
import { MarketModule } from './MarketModule'

export default function MarketWorkbenchPage({ active = true }: WorkbenchPageProps) {
  return <MarketModule active={active} />
}
