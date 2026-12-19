import { useEffect } from 'react'
import { shellBroker } from './broker'
import { useFeatures } from './features'
import { useLiveEvent } from './live'

/**
 * Mounts once at the shell root to keep `shellBroker` synchronized with per-device
 * module feature switches and live SSE topology invalidations.
 *
 * First-party built-in modules (`rss`, `collect`, `notes`, `projects`) render their own
 * full-fidelity native actions directly on their toolbars (preserving stateful indicators,
 * HTML snapshot persistence, versioned Markdown export, and Daily Note support), while
 * `<SlotActionBar>` and `<SlotCardHost>` remain clean extension points for third-party
 * plugins and dynamic external connectors.
 */
export function BuiltinSlotBridge() {
  const { enabled } = useFeatures()

  useEffect(() => {
    shellBroker.setModuleEnabledCheck((id) => (id === 'books' ? enabled('rss') : enabled(id)))
  }, [enabled])

  useEffect(() => {
    void shellBroker.refreshTopology()
  }, [enabled])

  useLiveEvent((m) => {
    if (
      m.type === 'summary.invalidate' ||
      m.type === 'plugins.changed' ||
      m.type === 'connectors.changed' ||
      m.type === 'reset'
    ) {
      void shellBroker.refreshTopology()
    }
  })

  return null
}
