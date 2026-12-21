import { lazy } from 'react'
import { configureNotesIntegrations, configureNotesRuntime } from '@workbench-modules/notes'
import { api } from '../../api'
import {
  emitSettingsChanged,
  moduleSettingsTab,
  useRegisterCommands,
  useRegisterSearch,
  useSettingsChanged,
  useShell,
} from '../context'
import { useFeatures } from '../features'
import { readHash, writeHash } from '../hash'
import { ShellLayout } from '../Layout'
import { useLiveEvent } from '../live'
import { isMobileHash, mobileHref } from '../../mobile/route'
import { copyText } from '../../ui/clipboard'
import { computeLineDiff } from '../../ui/diff'
import { Dialog, Drawer, Field } from '../../ui/forms'
import { FullscreenComposer } from '../../ui/FullscreenComposer'
import { EmptyState, Notice, Pill, RowMenu, Segmented, Tag } from '../../ui/kit'
import { fmtAgo } from '../../workbench/shared'
import { SlotActionBar } from '../../components/SlotHost'
import { AIStatusCard } from '../../components/settings/AIStatusCard'
import { PaneSaveBar } from '../../components/settings/PaneSaveBar'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { AssetPickerModal } from '@workbench-modules/assets/AssetPickerModal'
import { assetsApi } from '@workbench-modules/assets/api'
import { collectApi, openCollectItem } from '@workbench-modules/collect/api'
import { WarningEditorModal } from '@workbench-modules/warnings/WarningsUI'
import { warningsApi } from '@workbench-modules/warnings/api'
import { decodeSnapshot, SnapshotCard } from '../../plugins/SnapshotCard'
import { refreshPluginSnapshots } from '../../plugins/snapshots'
import { ArticlePickerPanel } from './articleRef'
import { CollectBlock, CollectPickerPanel } from './collectRef'
import { MarketBlock, MarketPickerPanel } from './marketRef'
import { PluginBlock, PluginChip, PluginRefPicker, pluginSlashItems } from './pluginRef'
import { WarningBlock, WarningBlockCard } from './warningRef'

const CollectBlockCard = lazy(() => import('./collectRef').then((m) => ({ default: m.CollectBlockCard })))
const MarketCard = lazy(() => import('./marketRef').then((m) => ({ default: m.MarketCard })))

let installed = false

export function installFlagshipNotesHost() {
  if (installed) return
  installed = true

  configureNotesRuntime({
    api,
    useShell,
    useFeatures,
    useLiveEvent,
    useRegisterCommands,
    useRegisterSearch,
    useSettingsChanged,
    emitSettingsChanged,
    moduleSettingsTab,
    readHash,
    writeHash: (m, t = '') => writeHash(m, t),
    isMobileHash,
    mobileHref,
    copyText,
    computeLineDiff,
    fmtAgo,
    ShellLayout,
    Dialog,
    Drawer,
    Field,
    EmptyState,
    Pill,
    Tag,
    Notice,
    RowMenu,
    Segmented,
    FullscreenComposer,
    SlotActionBar,
    AIStatusCard,
    PaneSaveBar,
  })

  configureNotesIntegrations({
    extraExtensions: () => [MarketBlock, PluginBlock, PluginChip, WarningBlock, CollectBlock],
    pluginSlashItems,
    ArticlePickerPanel,
    MarketPickerPanel,
    CollectPickerPanel,
    PluginRefPicker,
    AssetPickerModal,
    WarningEditorModal,
    WarningBlockCard,
    CollectBlockCard,
    MarketCard,
    SnapshotCard,
    decodeSnapshot,
    refreshPluginSnapshots,
    GenerateCardsModal,
    listAssetSources: () => assetsApi.listSources(),
    warningsApi,
    collectApi,
    openCollectItem,
  })
}

installFlagshipNotesHost()
