import { configureHotIntegrations } from '@workbench-modules/hot/integrations'
import { configureHotRuntime } from '@workbench-modules/hot/runtime'
import { api } from '../../api'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { Markdown } from '../../components/Markdown'
import { useModuleSettingsTab } from '../../components/settings/useModuleSettingsTab'
import { streamSSE } from '../../modules/ai/api'
import { CollectButton } from '@workbench-modules/collect/Button'
import { ShellLayout, SidebarNav } from '../Layout'
import { emitSettingsChanged, moduleSettingsTab, useRegisterCommands, useShell } from '../context'
import { useFeatures } from '../features'
import { initialTab, readHash, writeHash } from '../hash'
import { useLiveEvent } from '../live'
import { copyText } from '../../ui/clipboard'
import { Drawer, Field, SettingRow, Switch } from '../../ui/forms'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, RowMenu, SearchField, Segmented, Tag, Toolbar } from '../../ui/kit'
import { Widget } from '../../workbench/HomeWidgets'

let installed = false

export function installFlagshipHotHost() {
  if (installed) return
  installed = true

  configureHotRuntime({
    api,
    streamSSE: streamSSE as any,
    useShell,
    useFeatures,
    useLiveEvent,
    useRegisterCommands,
    emitSettingsChanged,
    moduleSettingsTab,
    useModuleSettingsTab,
    initialTab,
    readHash,
    writeHash: (m, t = '') => writeHash(m, t),
    copyText,
    ShellLayout,
    SidebarNav,
    Widget,
    Drawer,
    Field,
    Switch,
    SettingRow,
    Card,
    EmptyState,
    Notice,
    Page,
    PageHeader,
    Pill,
    RowMenu,
    SearchField,
    Segmented,
    Tag,
    Toolbar,
  })

  configureHotIntegrations({
    Markdown,
    CollectButton,
    GenerateCardsModal,
  })
}

installFlagshipHotHost()
