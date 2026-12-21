import { configureRSSRuntime } from '@workbench-modules/rss/runtime'
import { api, formatTime } from '../../api'
import { EpisodePlayerCard } from '../../components/AudioDock'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { SlotActionBar, SlotCardHost } from '../../components/SlotHost'
import { AIStatusCard } from '../../components/settings/AIStatusCard'
import { PaneSaveBar } from '../../components/settings/PaneSaveBar'
import { useMediaQuery } from '../../hooks/useMediaQuery'
import { aiApi, streamEvents, streamSSE } from '../../modules/ai/api'
import { CollectButton, CollectedMark } from '@workbench-modules/collect/Button'
import { excerptPlain, TagChip, useCollectTags } from '@workbench-modules/collect/tags'
import { collectApi, collectLookup, hostOf, itemTitle, openCollectItem, resolveRSSArticle } from '@workbench-modules/collect/api'
import { ShellLayout } from '../Layout'
import { useAudioPlayer } from '../audio'
import { emitSettingsChanged, moduleSettingsTab, useRegisterCommands, useRegisterSearch, useSettingsChanged, useShell } from '../context'
import { useFeatures } from '../features'
import { useViewLater } from '../later'
import { useLiveEvent } from '../live'
import { claimMediaPlayback, onOtherMediaPlay, reportVoiceActive } from '../mediaBus'
import { useVideoPlayer } from '../video'
import { tokenApi } from '../../ui/apiTokens'
import { COPY_FAILED, copyText } from '../../ui/clipboard'
import { Dialog, Field, Switch } from '../../ui/forms'
import { Card, EmptyState, Notice, Pill, SearchField, Segmented, Tag } from '../../ui/kit'
import { Widget } from '../../workbench/HomeWidgets'
import { fmtAgo } from '../../workbench/shared'

let installed = false

export function installFlagshipRSSHost() {
  if (installed) return
  installed = true

  configureRSSRuntime({
    api,
    formatTime,
    fmtAgo,
    copyText,
    COPY_FAILED,
    moduleSettingsTab,
    emitSettingsChanged,
    useSettingsChanged,
    useShell: useShell as any,
    useFeatures: useFeatures as any,
    useLiveEvent: useLiveEvent as any,
    useRegisterCommands: useRegisterCommands as any,
    useRegisterSearch: useRegisterSearch as any,
    useMediaQuery,
    useAudioPlayer,
    useVideoPlayer,
    useViewLater,
    claimMediaPlayback: claimMediaPlayback as any,
    onOtherMediaPlay: onOtherMediaPlay as any,
    reportVoiceActive: reportVoiceActive as any,
    streamSSE: streamSSE as any,
    streamEvents: streamEvents as any,
    aiApi,
    tokenApi,
    collectApi,
    collectLookup,
    openCollectItem,
    resolveRSSArticle,
    hostOf,
    itemTitle,
    excerptPlain,
    useCollectTags,
    loadFoliate: async () => {
      await import('../../vendor/foliate-js/view.js')
      const { makeBook } = await import('../../vendor/foliate-js/view.js')
      const { Overlayer } = await import('../../vendor/foliate-js/overlayer.js')
      return { makeBook, Overlayer }
    },
    ShellLayout,
    Card,
    Dialog,
    EmptyState,
    Field,
    Notice,
    Pill,
    SearchField,
    Segmented,
    Switch,
    Tag,
    Widget,
    SlotActionBar,
    SlotCardHost,
    GenerateCardsModal,
    EpisodePlayerCard,
    AIStatusCard,
    PaneSaveBar,
    CollectButton,
    CollectedMark,
    TagChip,
  })
}

installFlagshipRSSHost()
