import React, { useEffect } from 'react'
import type { WorkbenchPageProps } from '@workbench/sdk'
import { bindGitHubContext, dispatchGitHubLiveEvent } from './runtime'
import { GitHubModule } from './GitHubModule'

export default function GitHubWorkbenchPage({ ctx, active = true }: WorkbenchPageProps) {
  bindGitHubContext(ctx)

  useEffect(() => {
    bindGitHubContext(ctx)
    return ctx.events.subscribe((ev) => {
      if (ev.type === 'github.changed' || ev.type === 'reset') {
        dispatchGitHubLiveEvent(ev)
      }
    })
  }, [ctx])

  return <GitHubModule active={active} />
}
