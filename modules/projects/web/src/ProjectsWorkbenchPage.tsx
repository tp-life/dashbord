import React, { useEffect } from 'react'
import type { WorkbenchPageProps } from '@workbench/sdk'
import { bindProjectsContext, dispatchProjectsLiveEvent } from './runtime'
import { ProjectsModule } from './ProjectsModule'

export default function ProjectsWorkbenchPage({ ctx, active = true }: WorkbenchPageProps) {
  bindProjectsContext(ctx)

  useEffect(() => {
    bindProjectsContext(ctx)
    return ctx.events.subscribe((ev) => {
      if (
        ev.type === 'projects.changed' ||
        ev.type === 'schedule.changed' ||
        ev.type === 'notes.changed' ||
        ev.type.startsWith('task.')
      ) {
        dispatchProjectsLiveEvent(ev)
      }
    })
  }, [ctx])

  return <ProjectsModule active={active} />
}
