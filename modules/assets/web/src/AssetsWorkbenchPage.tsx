import React from 'react'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import { bindAssetsContext } from './runtime'
import { AssetsModule } from './AssetsModule'

export default function AssetsWorkbenchPage({ ctx }: { ctx: WorkbenchModuleContext }) {
  bindAssetsContext(ctx)
  return <AssetsModule active={true} />
}
