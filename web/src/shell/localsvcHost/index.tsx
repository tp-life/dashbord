import { configureLocalRuntime } from '@workbench-modules/localsvc/runtime'
import { api, formatBytes, formatTime, wsUrl } from '../../api'
import { CapabilityUnavailable } from '../../components/CapabilityUnavailable'
import { EnvVarsEditor } from '../../components/EnvVarsEditor'
import { useEscape } from '../../hooks/useEscape'
import { useFormGuard } from '../../hooks/useFormGuard'
import { startPolling } from '../../hooks/usePolling'
import { lazyComponent } from '../../ui/lazyComponent'
import { moduleSettingsTab, useRegisterCommands, useRegisterSearch, useSettingsChanged, useShell } from '../context'
import { CAP, useCapability, useFeatures, useHostLabel } from '../features'
import { OPEN_REF_EVENT } from '../live'
import { modKey } from '../platform'
import { LazyMount } from '../../ui/LazyMount'
import { PathPickButton } from '../../ui/PathPickButton'
import { Dialog, Field } from '../../ui/forms'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, RowMenu, SearchField, Segmented, StatGrid, StatTile, StatusDot, Toolbar, useSamples } from '../../ui/kit'
import { useFocusTrap } from '../../ui/modal'

const QuickExposeModal = lazyComponent(() => import('@workbench-modules/frp/QuickExposeModal').then((m) => m.QuickExposeModal))

let installed = false

export function installFlagshipLocalHost() {
  if (installed) return
  installed = true
  configureLocalRuntime({
    CAP,
    CapabilityUnavailable,
    Card,
    Dialog,
    EmptyState,
    EnvVarsEditor,
    Field,
    LazyMount,
    Notice,
    OPEN_REF_EVENT,
    Page,
    PageHeader,
    PathPickButton,
    Pill,
    QuickExposeModal,
    RowMenu,
    SearchField,
    Segmented,
    StatGrid,
    StatTile,
    StatusDot,
    Toolbar,
    api,
    formatBytes,
    formatTime,
    modKey,
    moduleSettingsTab,
    startPolling,
    useCapability,
    useEscape,
    useFeatures,
    useFocusTrap,
    useFormGuard,
    useHostLabel,
    useRegisterCommands,
    useRegisterSearch,
    useSamples,
    useSettingsChanged,
    useShell,
    wsUrl,
  })
}

installFlagshipLocalHost()
