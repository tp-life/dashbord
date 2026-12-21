import React, { useEffect } from 'react'
import type { WorkbenchPageProps } from '@workbench/sdk'
import { bindDevtoolsContext, dispatchDevtoolsLiveEvent } from './runtime'
import { DevtoolsModule } from './DevtoolsModule'

export default function DevtoolsWorkbenchPage({ ctx, active = true }: WorkbenchPageProps) {
  bindDevtoolsContext(ctx)

  useEffect(() => {
    bindDevtoolsContext(ctx)
    return ctx.events.subscribe((ev) => {
      if (ev.type === 'devtools.changed' || ev.type === 'reset') {
        dispatchDevtoolsLiveEvent(ev)
      }
    })
  }, [ctx])

  return <DevtoolsModule active={active} />
}
