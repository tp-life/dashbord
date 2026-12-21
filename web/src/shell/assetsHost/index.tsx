import { configureAssetsRuntime } from '@workbench-modules/assets/runtime'
import { api, formatBytes } from '../../api'
import { ConfirmModal } from '../../components/ConfirmModal'
import { ShellLayout } from '../Layout'
import { useAudioPlayer } from '../audio'
import { useShell } from '../context'
import { useFeatures } from '../features'
import { LOCATION_EVENT } from '../hash'
import { openLink, useLiveEvent } from '../live'
import { PathPickButton } from '../../ui/PathPickButton'
import { COPY_FAILED, copyText } from '../../ui/clipboard'
import { Dialog, Field, SettingRow, Switch } from '../../ui/forms'
import { Card, EmptyState, Notice, Segmented } from '../../ui/kit'
import { Widget } from '../../workbench/HomeWidgets'

let installed = false

export function installFlagshipAssetsHost() {
  if (installed) return
  installed = true

  configureAssetsRuntime({
    api,
    formatBytes,
    copyText,
    COPY_FAILED,
    LOCATION_EVENT,
    openLink,
    useShell: useShell as any,
    useFeatures: useFeatures as any,
    useLiveEvent: useLiveEvent as any,
    useAudioPlayer,
    ShellLayout,
    Card,
    EmptyState,
    Notice,
    Segmented,
    Dialog,
    Field,
    SettingRow,
    Switch,
    PathPickButton,
    ConfirmModal,
    Widget,
  })
}

installFlagshipAssetsHost()
