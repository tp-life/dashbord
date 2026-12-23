/** Well-known capability IDs (internal/features/capabilities.go). */
export const CAP = {
  exec: 'exec',
  localServices: 'local.services',
  projectScripts: 'projects.scripts',
  localBuild: 'deploy.build',
  fileBrowser: 'deploy.fs',
  codeRunner: 'practice.run',
  localTerminal: 'terminal.local',
  localInstall: 'connectors.install',
  privateNet: 'net.private',
  localFrpc: 'frp.local',
  autostart: 'autostart',
  toolBinaries: 'tools.binary',
} as const
