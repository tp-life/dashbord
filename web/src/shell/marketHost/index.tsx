import { configureMarketRuntime } from '@workbench-modules/market/runtime'
import { api } from '../../api'
import { useEscape } from '../../hooks/useEscape'
import { startPolling } from '../../hooks/usePolling'
import { streamSSE } from '../../modules/ai/api'
import { warningsApi } from '@workbench-modules/warnings/api'
import { ModuleFooterSettings, ShellLayout, SidebarNav } from '../Layout'
import { moduleSettingsTab, useRegisterCommands, useShell } from '../context'
import { pageNotificationsEnabled } from '../desktop'
import { initialTab, readHash, writeHash } from '../hash'
import { OPEN_REF_EVENT, useLiveEvent } from '../live'
import { isPageHidden, subscribePageVisibility, usePageVisible } from '../visibility'
import { Switch } from '../../ui/forms'
import { Card, Notice, Page, PageHeader, RowMenu, Segmented } from '../../ui/kit'
import { useFocusTrap } from '../../ui/modal'

let installed = false

export function installFlagshipMarketHost() {
  if (installed) return
  installed = true

  configureMarketRuntime({
    api,
    streamSSE: streamSSE as any,
    startPolling,
    openRefEvent: OPEN_REF_EVENT,
    pageNotificationsEnabled,
    isPageHidden,
    subscribePageVisibility,
    usePageVisible,
    useEscape,
    useFocusTrap: useFocusTrap as any,
    useShell: useShell as any,
    useLiveEvent,
    useRegisterCommands,
    moduleSettingsTab,
    initialTab,
    readHash,
    writeHash: (m, t = '') => writeHash(m, t),
    listActiveWarnings: (scene) => warningsApi.list({ status: 'active', scene }),
    ShellLayout,
    SidebarNav,
    ModuleFooterSettings,
    Switch,
    Card,
    Notice,
    Page,
    PageHeader,
    RowMenu,
    Segmented,
  })
}

installFlagshipMarketHost()
