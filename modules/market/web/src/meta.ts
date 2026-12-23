import { CandlestickChart } from 'lucide-react'
import type { WorkbenchModuleMeta } from '@workbench/sdk'

/** Rail / palette metadata of the module (its declaration spreads it; hosts read it without loading the module). */
export const marketMeta: WorkbenchModuleMeta = {
  id: 'market',
  title: '行情',
  subtitle: 'A 股与加密货币行情',
  icon: 'CandlestickChart',
  iconComponent: CandlestickChart,
  group: '信息',
}
