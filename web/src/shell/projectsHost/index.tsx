import { configureProjectsIntegrations, configureProjectsRuntime } from '@workbench-modules/projects'
import { api, formatBytes } from '../../api'
import { SlotActionBar } from '../../components/SlotHost'
import { startPolling } from '../../hooks/usePolling'
import { streamSSE } from '../../modules/ai/api'
import { ProjectAssetsCard } from '@workbench-modules/assets/ProjectAssetsCard'
import { useDeployController } from '@workbench-modules/deploy/DeployModule'
import { FolderPickerModal } from '@workbench-modules/deploy/components/FolderPickerModal'
import { ServiceEditorModal, ServiceTypeBadge } from '@workbench-modules/deploy/components/ServiceEditor'
import { LOCAL_KEYS, useLocalController } from '@workbench-modules/localsvc/LocalModule'
import { HostLink } from '@workbench-modules/frp/FrpPages'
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
