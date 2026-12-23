import { marketMeta } from './meta'
import type { WorkbenchModuleUI } from '@workbench/sdk'

export { sortQuotes } from './runtime'
export type { MarketSort } from './runtime'
export { MarketModule } from './MarketModule'
export { MarketAlerts, MarketDetailHost } from './Host'
export { TickerBar } from './Ticker'
export { MarketSettingsPane, MarketFooterSettings } from './FooterSettings'
export * from './api'

export const marketWorkbenchModule: WorkbenchModuleUI = {
  ...marketMeta,
  lazyPage: () => import('./MarketWorkbenchPage'),
}

export default marketWorkbenchModule
