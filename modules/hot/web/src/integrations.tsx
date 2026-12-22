import React from 'react'

// Markdown is the shell's (host renderer behind the kernel component seam).
export { Markdown } from '@workbench/shell'

export interface HotHostIntegrations {
  CollectButton?: React.ComponentType<any>
  GenerateCardsModal?: React.ComponentType<any>
}

let integrations: HotHostIntegrations = {}

export function configureHotIntegrations(next: HotHostIntegrations) {
  integrations = { ...integrations, ...next }
}

export function getHotIntegrations(): HotHostIntegrations {
  return integrations
}

export function CollectButton(props: any) {
  if (!integrations.CollectButton) return null
  const Comp = integrations.CollectButton
  return <Comp {...props} />
}

export function GenerateCardsModal(props: any) {
  if (!integrations.GenerateCardsModal) return null
  const Comp = integrations.GenerateCardsModal
  return <Comp {...props} />
}
