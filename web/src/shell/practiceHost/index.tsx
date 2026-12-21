import { lazy } from 'react'
import { configurePracticeRuntime } from '@workbench-modules/practice/runtime'
import { api } from '../../api'
import { Markdown } from '../../components/Markdown'
import { ModuleDisabled } from '../../components/ModuleDisabled'
import { AIStatusCard } from '../../components/settings/AIStatusCard'
import { PaneSaveBar } from '../../components/settings/PaneSaveBar'
import { useModuleSettingsTab } from '../../components/settings/useModuleSettingsTab'
import { codelabApi } from '@workbench-modules/codelab/api'
import { ShellLayout, SidebarNav } from '../Layout'
import { emitSettingsChanged, moduleSettingsTab, useRegisterCommands, useShell } from '../context'
import { CAP, useCapability, useFeatures } from '../features'
import { readHash, writeHash } from '../hash'
import { OPEN_REF_EVENT, useLiveEvent } from '../live'
import { Dialog, Field, SettingRow, Switch } from '../../ui/forms'
import { Card, EmptyState, MeterBar, Notice, Page, PageHeader, Pill, RowMenu, SearchField, Segmented, StatGrid, StatTile, Tag, Toolbar } from '../../ui/kit'
import { lazyComponent } from '../../ui/lazyComponent'
import { Widget } from '../../workbench/HomeWidgets'
import { loadCodelabHighlighting } from '../codelabHost'

const ReposOverview = lazy(() => import('@workbench-modules/codelab/ReposOverview').then((m) => ({ default: m.ReposOverview })))
const RecommendedView = lazy(() => import('@workbench-modules/codelab/RecommendedView').then((m) => ({ default: m.RecommendedView })))
const RepoReader = lazy(() =>
  Promise.all([import('@workbench-modules/codelab/RepoReader'), loadCodelabHighlighting()]).then(([m]) => ({ default: m.RepoReader })),
)
const CodeEditor = lazyComponent(() => import('../../components/CodeEditor').then((m) => m.CodeEditor))

let installed = false

export function installFlagshipPracticeHost() {
  if (installed) return
  installed = true

  configurePracticeRuntime({
    api,
    readHash: readHash as any,
    writeHash: (m, t = '') => writeHash(m, t),
    OPEN_REF_EVENT,
    CAP: CAP as any,
    moduleSettingsTab,
    emitSettingsChanged,
    useShell: useShell as any,
    useFeatures: useFeatures as any,
    useCapability: useCapability as any,
    useLiveEvent: useLiveEvent as any,
    useRegisterCommands: useRegisterCommands as any,
    useModuleSettingsTab: useModuleSettingsTab as any,
    codelabApi: codelabApi as any,
    ReposOverview,
    RecommendedView,
    RepoReader,
    ShellLayout,
    SidebarNav,
    CodeEditor,
    Markdown,
    ModuleDisabled,
    AIStatusCard,
    PaneSaveBar,
    Dialog,
    Field,
    SettingRow,
    Switch,
    Card,
    EmptyState,
    MeterBar,
    Notice,
    Page,
    PageHeader,
    Pill,
    RowMenu,
    SearchField,
    Segmented,
    StatGrid,
    StatTile,
    Tag,
    Toolbar,
    Widget,
  })
}

installFlagshipPracticeHost()
