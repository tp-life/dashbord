import { TrendingUp } from 'lucide-react'
import type { WorkbenchModuleUI } from '@workbench/sdk'

export { configureMarketRuntime, bindMarketContext, dispatchMarketLiveEvent, sortQuotes } from './runtime'
export type { MarketHostRuntime, MarketSort } from './runtime'
export { MarketModule } from './MarketModule'
export { MarketAlerts, MarketDetailHost } from './Host'
export { TickerBar } from './Ticker'
export { MarketSettingsPane, MarketFooterSettings } from './FooterSettings'
export * from './api'

export const marketWorkbenchModule: WorkbenchModuleUI = {
  id: 'market',
  title: '行情',
  icon: 'TrendingUp',
  iconComponent: TrendingUp,
  lazyPage: () => import('./MarketWorkbenchPage'),
  commands: [
    {
      id: 'market.open',
      title: '打开行情',
      sub: '查看 A 股、港股、美股与加密货币实时行情与提醒',
      run: (ctx) => ctx.navigate({ module: 'market' }),
    },
  ],
}

export default marketWorkbenchModule
