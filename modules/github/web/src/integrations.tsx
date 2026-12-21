import type React from 'react'

export interface GitHubHostIntegrations {
  addCodeLabRepo?: (opts: { remote_url: string; auto_clone: boolean }) => Promise<{ existed?: boolean }>
  importRemoteProject?: (req: {
    mode: 'reference'
    items: Array<{ name: string; repo_url: string; github_repo: string; default_branch: string; description: string }>
  }) => Promise<{ results?: Array<{ project?: any; error?: string }>; errors?: Array<{ error?: string }> }>
  CloneProjectDialog?: React.ComponentType<{ project: any; onClose: () => void; onCloned: (project: any) => void }>
  renderMarkdown?: (md: string) => string
  buildReadmeHtml?: (
    repo: { id: string; github_repo: string; repo_remote: string; default_branch: string },
    readme: { exists: true; source: 'remote'; format: 'markdown'; path: string; content: string; raw_base_url: string },
  ) => string
}

let integrations: GitHubHostIntegrations = {}

export function configureGitHubIntegrations(next: GitHubHostIntegrations) {
  integrations = { ...integrations, ...next }
}

export function getGitHubIntegrations(): GitHubHostIntegrations {
  return integrations
}
