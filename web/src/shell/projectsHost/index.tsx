import { configureProjectsIntegrations } from '@workbench-modules/projects/integrations'
import { configureProjectsRuntime } from '@workbench-modules/projects/runtime'
import { api, formatBytes } from '../../api'
import { SlotActionBar } from '../../components/SlotHost'
import { startPolling } from '../../hooks/usePolling'
import { streamSSE } from '../../modules/ai/api'
import { useDeployController } from '@workbench-modules/deploy/DeployModule'
import { LOCAL_KEYS, useLocalController } from '@workbench-modules/localsvc/LocalModule'
import { HostLink } from '@workbench-modules/frp/FrpPages'
import { ServiceTypeBadge } from '@workbench-modules/deploy/components/ServiceTypeBadge'
import { ModuleFooterSettings, ShellLayout, SidebarNav } from '../Layout'
import { emitSettingsChanged, moduleSettingsTab, useRegisterCommands, useSettingsChanged, useShell } from '../context'
import { useCapability, useFeatures } from '../features'
import { deployTabKey, localTabKey, readHash, writeHash } from '../hash'
import { openLink, useLiveEvent } from '../live'
import { chooseDirectory } from '../../ui/PathPickButton'
import { copyText } from '../../ui/clipboard'
import { Dialog, Field, SettingRow, Switch } from '../../ui/forms'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, RowMenu, SearchField, Segmented, Tag, Toolbar } from '../../ui/kit'
import { useModuleLabel } from '../../workbench/shared'
import { LocalRunCard } from './LocalRunCard'
import { lazyComponent } from '../../ui/lazyComponent'

const ProjectAssetsCard = lazyComponent(() => import('@workbench-modules/assets/ProjectAssetsCard').then((m) => m.ProjectAssetsCard))
const FolderPickerModal = lazyComponent(() => import('@workbench-modules/deploy/components/FolderPickerModal').then((m) => m.FolderPickerModal))
const ServiceEditorModal = lazyComponent(() => import('@workbench-modules/deploy/components/ServiceEditor').then((m) => m.ServiceEditorModal))

let installed = false

export function installFlagshipProjectsHost() {
  if (installed) return
  installed = true

  configureProjectsRuntime({
    api,
    formatBytes,
    streamSSE: streamSSE as any,
    startPolling,
    useShell,
    useFeatures,
    useCapability: useCapability as any,
    useLiveEvent,
    useRegisterCommands,
    useSettingsChanged,
    emitSettingsChanged,
    moduleSettingsTab,
    useModuleLabel,
    openLink,
    readHash,
    writeHash: (m, t = '') => writeHash(m, t),
    deployTabKey,
    localTabKey,
    chooseDirectory,
    copyText,
    ShellLayout,
    SidebarNav,
    ModuleFooterSettings,
    SlotActionBar,
    Dialog,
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

  configureProjectsIntegrations({
    useDeployController: useDeployController as any,
    useLocalController: useLocalController as any,
    LOCAL_KEYS,
    ServiceEditorModal,
    ServiceTypeBadge,
    FolderPickerModal,
    ProjectAssetsCard,
    LocalRunCard,
    HostLink,
  })
}

installFlagshipProjectsHost()
