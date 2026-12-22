/*
 * Feature switches, host capabilities and host info are the kernel's (@workbench/shell services,
 * kernel v0.4; defaults for not-yet-listed modules come from shell/hostConfig.ts). This file
 * forwards them and keeps the flagship's capability IDs.
 */

export {
  FeaturesProvider,
  useCapability,
  useFeatures,
  useHostInfo,
  useHostLabel,
  type Capability,
  type FeatureState,
  type HostInfo,
} from '@workbench/shell'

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
