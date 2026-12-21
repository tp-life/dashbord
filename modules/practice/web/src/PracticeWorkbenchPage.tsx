import React from 'react'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import { bindPracticeContext } from './runtime'
import { PracticeModule } from './PracticeModule'

export default function PracticeWorkbenchPage({ ctx }: { ctx: WorkbenchModuleContext }) {
  bindPracticeContext(ctx)
  return <PracticeModule active={true} />
}
