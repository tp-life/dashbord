import React from 'react'

export interface HotHostIntegrations {
  Markdown?: React.ComponentType<{ text: string; className?: string }>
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

export function Markdown({ text, className = '' }: { text: string; className?: string }) {
  if (integrations.Markdown) {
    const Comp = integrations.Markdown
    return <Comp text={text} className={className} />
  }
  return <pre className={`whitespace-pre-wrap break-words font-sans text-[13px] leading-relaxed text-body ${className}`}>{text}</pre>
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
