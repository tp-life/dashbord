import { configureCollectRuntime } from '@workbench-modules/collect/runtime'
import { api, formatBytes, formatTime } from '../../api'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { SlotActionBar } from '../../components/SlotHost'
import { streamSSE } from '../../modules/ai/api'
import { SELECTION_PROMPTS, useSelectionToolbar } from '@workbench-modules/rss/selection'
import { openArticle, rssApi, videoApi } from '@workbench-modules/rss/api'
import { ShellLayout, SidebarNav } from '../Layout'
import { useAudioPlayer } from '../audio'
import { emitSettingsChanged, moduleSettingsTab, useRegisterCommands, useRegisterSearch, useSettingsChanged, useShell } from '../context'
import { useFeatures } from '../features'
import { LOCATION_EVENT, writeHash } from '../hash'
import { openLink, useLiveEvent } from '../live'
import { useVideoPlayer } from '../video'
import { EXTENSION_SCOPES, extensionScopeLabel, tokenApi } from '../../ui/apiTokens'
import { COPY_FAILED, copyText } from '../../ui/clipboard'
import { Dialog, Drawer, Field, SettingRow, Switch } from '../../ui/forms'
import { Card, EmptyState, Notice, Page, PageHeader, RowMenu, SearchField, Segmented, Toolbar } from '../../ui/kit'
import { lazyComponent } from '../../ui/lazyComponent'
import { Widget } from '../../workbench/HomeWidgets'

const SaveFromCollectModal = lazyComponent(() => import('@workbench-modules/assets/SaveFromCollectModal').then((m) => m.SaveFromCollectModal))
const CompanionPanel = lazyComponent(() => import('@workbench-modules/rss/Companion').then((m) => m.CompanionPanel))

let installed = false

export function installFlagshipCollectHost() {
  if (installed) return
  installed = true

  configureCollectRuntime({
    api,
    formatBytes,
    formatTime,
    copyText,
    COPY_FAILED,
    LOCATION_EVENT,
    writeHash: (m, t = '') => writeHash(m, t),
    openLink,
    moduleSettingsTab,
    emitSettingsChanged,
    useSettingsChanged,
    useShell: useShell as any,
    useFeatures: useFeatures as any,
    useLiveEvent: useLiveEvent as any,
    useRegisterCommands: useRegisterCommands as any,
    useRegisterSearch: useRegisterSearch as any,
    useAudioPlayer,
    useVideoPlayer,
    streamSSE: streamSSE as any,
    ShellLayout,
    SidebarNav,
    Card,
    EmptyState,
    Notice,
    Page,
    PageHeader,
    RowMenu,
    SearchField,
    Segmented,
    Toolbar,
    Dialog,
    Drawer,
    Field,
    SettingRow,
    Switch,
    Widget,
    SlotActionBar,
    SaveFromCollectModal: SaveFromCollectModal as any,
    GenerateCardsModal,
    CompanionPanel,
    SELECTION_PROMPTS,
    useSelectionToolbar: useSelectionToolbar as any,
    openArticle,
    booksFromCollect: async (itemId: string) => {
      const { booksApi } = await import('@workbench-modules/rss/books/api')
      return booksApi.fromCollect(itemId)
    },
    videoApi,
    rssApi,
    tokenApi,
    EXTENSION_SCOPES,
    extensionScopeLabel,
  })
}

installFlagshipCollectHost()
