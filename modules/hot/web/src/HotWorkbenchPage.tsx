import React, { useEffect } from 'react'
import type { WorkbenchPageProps } from '@workbench/sdk'
import { bindHotContext, dispatchHotLiveEvent } from './runtime'
import { HotModule } from './HotModule'

export default function HotWorkbenchPage({ ctx, active = true }: WorkbenchPageProps) {
  bindHotContext(ctx)

  useEffect(() => {
    bindHotContext(ctx)
    return ctx.events.subscribe((ev) => {
      if (ev.type === 'hot.changed' || ev.type === 'reset') {
        dispatchHotLiveEvent(ev)
      }
    })
  }, [ctx])

  return <HotModule active={active} />
}
