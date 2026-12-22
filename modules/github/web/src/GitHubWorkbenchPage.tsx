import type { WorkbenchPageProps } from '@workbench/sdk'
import { GitHubModule } from './GitHubModule'

export default function GitHubWorkbenchPage({ active = true }: WorkbenchPageProps) {
  return <GitHubModule active={active} />
}
