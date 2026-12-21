import React, { useEffect } from 'react'
import type { WorkbenchPageProps } from '@workbench/sdk'
import { bindMarketContext, dispatchMarketLiveEvent } from './runtime'
import { MarketModule } from './MarketModule'

export default function MarketWorkbenchPage({ ctx, active = true }: WorkbenchPageProps) {
  bindMarketContext(ctx)

  useEffect(() => {
    bindMarketContext(ctx)
    return ctx.events.subscribe((ev) => {
      if (ev.type === 'market.changed' || ev.type === 'market.alert' || ev.type === 'reset') {
        dispatchMarketLiveEvent(ev)
      }
    })
  }, [ctx])

  return <MarketModule active={active} />
}
