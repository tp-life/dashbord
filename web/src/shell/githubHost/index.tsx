import { configureGitHubIntegrations } from '@workbench-modules/github/integrations'
import { configureGitHubRuntime } from '@workbench-modules/github/runtime'
import { remoteApi } from '@workbench-modules/projects/api'
import { api } from '../../api'
import { PaneSaveBar } from '../../components/settings/PaneSaveBar'
import { useModuleSettingsTab } from '../../components/settings/useModuleSettingsTab'
import { codelabApi } from '@workbench-modules/codelab/api'
import { ShellLayout, SidebarNav } from '../Layout'
import { emitSettingsChanged, moduleSettingsTab, useRegisterCommands, useSettingsChanged, useShell } from '../context'
import { useFeatures } from '../features'
import { initialTab, readHash, writeHash } from '../hash'
import { useLiveEvent, useModuleSummary } from '../live'
import { Dialog, Drawer, Field, SettingRow, Switch } from '../../ui/forms'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, SearchField, Segmented, StatusDot, Tag, Toolbar } from '../../ui/kit'
import { Widget } from '../../workbench/HomeWidgets'

/**
 * The Markdown and README rendering (marked, DOMPurify, highlight.js) and the clone dialog, which only the
 * GitHub page uses: handed over while that page's chunk loads (see BUILTIN_PAGES in App.tsx), not with the
 * entry chunk.
 */
export function loadGitHubPageIntegrations(): Promise<void> {
  return Promise.all([
    import('@workbench-modules/notes/markdown'),
    import('@workbench-modules/projects/CloneProjectDialog'),
    import('@workbench-modules/projects/ReadmeCard'),
  ]).then(([{ renderMarkdown }, { CloneProjectDialog }, { buildReadmeHtml }]) =>
    configureGitHubIntegrations({
      CloneProjectDialog: CloneProjectDialog as any,
      renderMarkdown,
      buildReadmeHtml: buildReadmeHtml as any,
    }),
  )
}

let installed = false

export function installFlagshipGitHubHost() {
  if (installed) return
  installed = true

  configureGitHubRuntime({
    api,
    useShell,
    useFeatures,
    useLiveEvent,
    useModuleSummary: useModuleSummary as any,
    useRegisterCommands,
    useSettingsChanged,
    emitSettingsChanged,
    moduleSettingsTab,
    useModuleSettingsTab,
    initialTab,
    readHash,
    writeHash: (m, t = '') => writeHash(m, t),
    ShellLayout,
    SidebarNav,
    PaneSaveBar,
    Widget,
    Dialog,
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
    SearchField,
    Segmented,
    StatusDot,
    Tag,
    Toolbar,
  })

  configureGitHubIntegrations({
    addCodeLabRepo: (opts) => codelabApi.addRepo(opts),
    importRemoteProject: (req) => remoteApi.import(req),
  })
}

installFlagshipGitHubHost()
