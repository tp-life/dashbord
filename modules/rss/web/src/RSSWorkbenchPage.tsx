import React from 'react'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import { bindRSSContext } from './runtime'
import { RSSModule } from './RSSModule'

export default function RSSWorkbenchPage({ ctx }: { ctx: WorkbenchModuleContext }) {
  bindRSSContext(ctx)
  return <RSSModule active={true} />
}
