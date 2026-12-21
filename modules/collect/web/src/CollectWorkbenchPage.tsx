import React from 'react'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import { bindCollectContext } from './runtime'
import { CollectModule } from './CollectModule'

export default function CollectWorkbenchPage({ ctx }: { ctx: WorkbenchModuleContext }) {
  bindCollectContext(ctx)
  return <CollectModule active={true} />
}
