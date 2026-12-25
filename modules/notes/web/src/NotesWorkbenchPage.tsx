import React from 'react'
import type { WorkbenchPageProps } from '@workbench/sdk'
import { NotesModule } from './NotesModule'

/** The notes page under any workbench shell: the module reads the shell services itself (contract v2). */
export default function NotesWorkbenchPage({ active = true }: WorkbenchPageProps) {
  return <NotesModule active={active} />
}
