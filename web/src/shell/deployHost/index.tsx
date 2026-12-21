import { configureDeployRuntime } from '@workbench-modules/deploy/runtime'
import { projectsApi } from '@workbench-modules/projects/api'
import { AUTH_LOST_EVENT, api, formatBytes, formatTime, getCaddyFileKey, getCaddyLiveUrl, isPrivateIP, wsUrl } from '../../api'
import { EnvVarsEditor } from '../../components/EnvVarsEditor'
import { useEscape } from '../../hooks/useEscape'
import { useFormGuard } from '../../hooks/useFormGuard'
import { startPolling } from '../../hooks/usePolling'
import { useRegisterCommands, useSettingsChanged, useShell } from '../context'
import { CAP, useCapability, useHostInfo, useHostLabel } from '../features'
import { DEPLOY_HOST_EVENT, DEPLOY_PROJECT_EVENT, OPEN_REF_EVENT, OPEN_TASK_EVENT, openDeployHost, openLink, useLive, useLiveEvent } from '../live'
import { EXIT_MS, usePresence } from '../motion'
import { LOCAL_HOST_ID, isLocalHost } from '../../types'
import { LazyMount } from '../../ui/LazyMount'
import { copyText } from '../../ui/clipboard'
import { Dialog, Switch } from '../../ui/forms'
import { Card, EmptyState, MeterStat, Notice, Page, PageHeader, Pill, RowMenu, SearchField, Segmented, StatGrid, StatTile, StatusDot, Tag, Toolbar } from '../../ui/kit'
import { ModalShell, useFocusTrap } from '../../ui/modal'
import { AlertsBar } from '../../workbench/HomeModule'
import { useModuleLabel } from '../../workbench/shared'

let installed = false

export function installFlagshipDeployHost() {
  if (installed) return
  installed = true
  configureDeployRuntime({
    AUTH_LOST_EVENT,
    AlertsBar,
    CAP,
    Card,
    DEPLOY_HOST_EVENT,
    DEPLOY_PROJECT_EVENT,
    Dialog,
    EXIT_MS,
    EmptyState,
    EnvVarsEditor,
    LOCAL_HOST_ID,
    LazyMount,
    MeterStat,
    ModalShell,
    Notice,
    OPEN_REF_EVENT,
    OPEN_TASK_EVENT,
    Page,
    PageHeader,
    Pill,
    RowMenu,
    SearchField,
    Segmented,
    StatGrid,
    StatTile,
    StatusDot,
    Switch,
    Tag,
    Toolbar,
    api,
    copyText,
    formatBytes,
    formatTime,
    getCaddyFileKey,
    getCaddyLiveUrl,
    isLocalHost,
    isPrivateIP,
    markProjectDeployable: async (projectId: string) => {
      await projectsApi.meta(projectId, { kind: 'deploy' })
    },
    openDeployHost,
    openLink,
    startPolling,
    useCapability,
    useEscape,
    useFocusTrap,
    useFormGuard,
    useHostInfo,
    useHostLabel,
    useLive,
    useLiveEvent,
    useModuleLabel,
    usePresence,
    useRegisterCommands,
    useSettingsChanged,
    useShell,
    wsUrl,
  })
}

installFlagshipDeployHost()
