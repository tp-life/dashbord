import React, { useEffect } from 'react'
import type { WorkbenchPageProps } from '@workbench/sdk'
import { bindNotesContext, dispatchNotesLiveEvent } from './runtime'
import { NotesModule } from './NotesModule'

export default function NotesWorkbenchPage({ ctx, active = true }: WorkbenchPageProps) {
  bindNotesContext(ctx)

  useEffect(() => {
    bindNotesContext(ctx)
    return ctx.events.subscribe((ev) => {
      if (ev.type === 'notes.changed' || ev.type === 'preferences.changed' || ev.type === 'schedule.changed') {
        dispatchNotesLiveEvent(ev)
      }
    })
  }, [ctx])

  return <NotesModule active={active} />
}
