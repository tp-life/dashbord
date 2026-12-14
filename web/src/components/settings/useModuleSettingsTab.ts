import { useEffect } from 'react'
import { moduleSettingsTab, useSettingsChanged, useShell } from '../../shell/context'

/**
 * For modules whose 「设置」 nav item now opens the settings center: when the module lands on its
 * `settings` tab (nav click, deep link, command palette) open 设置 › <module> and go back to
 * `fallback`. `onSaved` runs when that pane saves, so the module can reload.
 */
export function useModuleSettingsTab<T extends string>(moduleId: string, tab: T, setTab: (t: T) => void, fallback: T, onSaved?: () => void) {
  const { openPanelSettings } = useShell()
  useEffect(() => {
    if (tab !== 'settings') return
    openPanelSettings(moduleSettingsTab(moduleId))
    setTab(fallback)
  }, [tab, moduleId, fallback, setTab, openPanelSettings])
  useSettingsChanged(moduleSettingsTab(moduleId), () => onSaved?.())
}
