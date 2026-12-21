import React, { useState } from 'react'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import { bindCodelabContext } from './runtime'
import { ReposOverview } from './ReposOverview'
import { RepoReader } from './RepoReader'

export default function CodelabWorkbenchPage({ ctx }: { ctx: WorkbenchModuleContext }) {
  bindCodelabContext(ctx)
  const [repo, setRepo] = useState<{ id: string; at?: { file: string; line?: number } } | null>(null)
  const [rev, setRev] = useState(0)
  const [addOpen, setAddOpen] = useState(false)
  if (repo) {
    return (
      <RepoReader
        key={repo.id}
        repoId={repo.id}
        start={repo.at}
        rev={rev}
        onBack={() => setRepo(null)}
        onReload={() => setRev((n) => n + 1)}
      />
    )
  }
  return (
    <ReposOverview
      rev={rev}
      addOpen={addOpen}
      onOpenAdd={() => setAddOpen(true)}
      onCloseAdd={() => setAddOpen(false)}
      onOpen={(id: string) => setRepo({ id })}
      onOpenSettings={() => {}}
      onReload={() => setRev((n) => n + 1)}
    />
  )
}
