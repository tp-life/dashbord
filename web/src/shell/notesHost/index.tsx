import { configureNotesIntegrations } from '@workbench-modules/notes/integrations'
import { configureNotesRuntime } from '@workbench-modules/notes/runtime'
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
import { assetsApi } from '@workbench-modules/assets/api'
import { collectApi, openCollectItem } from '@workbench-modules/collect/api'
import { warningsApi } from '@workbench-modules/warnings/api'
import { decodeSnapshot, SnapshotCard } from '../../plugins/SnapshotCard'
import { refreshPluginSnapshots } from '../../plugins/snapshots'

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
    loadEditorIntegrations: () => import('./editor').then((m) => m.editorIntegrations),
    SnapshotCard,
    decodeSnapshot,
    refreshPluginSnapshots,
    listAssetSources: () => assetsApi.listSources(),
    warningsApi,
    collectApi,
    openCollectItem,
  })
}

installFlagshipNotesHost()
