import { Component, memo, Suspense, useCallback, useLayoutEffect, useMemo, useState, type ReactNode } from 'react'
import type { PanelSlotContribution } from '@workbench/sdk'
import { useSlotPanels } from '@workbench/shell'
import type { ProjectsNavPayload, ProjectsNavSection } from './contract'

/*
 * Hosts the projects.nav.sections contributions (部署, 本机服务). Each contribution is a component that
 * keeps its section's state and publishes the section on every render; the host keeps the latest
 * published value per contribution. The memo boundary keeps a contribution from re-rendering when
 * projects re-renders with the same payload, so publishing never loops.
 */

type HostPayload = Omit<ProjectsNavPayload, 'publish'>
type Entry = PanelSlotContribution<ProjectsNavPayload>

class SectionBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false }
  static getDerivedStateFromError() {
    return { failed: true }
  }
  componentDidCatch(err: unknown) {
    console.error('[projects] nav section failed', err)
  }
  render() {
    return this.state.failed ? null : this.props.children
  }
}

const SectionHost = memo(function SectionHost({ entry, entryKey, payload, onPublish }: { entry: Entry; entryKey: string; payload: HostPayload; onPublish: (key: string, s: ProjectsNavSection | null) => void }) {
  const publish = useCallback((s: ProjectsNavSection | null) => onPublish(entryKey, s), [onPublish, entryKey])
  const p = useMemo<ProjectsNavPayload>(() => ({ ...payload, publish }), [payload, publish])
  const Render = entry.render
  return (
    <SectionBoundary>
      <Suspense fallback={null}>
        <Render payload={p} ctx={undefined as any} />
      </Suspense>
    </SectionBoundary>
  )
})

/** The published nav sections (in slot order) and the element that must stay mounted to keep them. */
export function useNavSections(payload: HostPayload): { host: ReactNode; sections: ProjectsNavSection[] } {
  const entries = useSlotPanels<ProjectsNavPayload>('projects.nav.sections')
  const [published, setPublished] = useState<Record<string, ProjectsNavSection | null>>({})
  const onPublish = useCallback((key: string, s: ProjectsNavSection | null) => setPublished((cur) => (cur[key] === s ? cur : { ...cur, [key]: s })), [])
  const keyed = entries.map((e) => ({ e, key: `${e.contributorId}:${e.id}` }))
  const sections = keyed.map(({ key }) => published[key]).filter((s): s is ProjectsNavSection => !!s)
  const host = (
    <>
      {keyed.map(({ e, key }) => (
        <SectionHost key={key} entry={e} entryKey={key} payload={payload} onPublish={onPublish} />
      ))}
    </>
  )
  return { host, sections }
}
