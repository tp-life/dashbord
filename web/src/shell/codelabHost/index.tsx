import { configureCodelabRuntime } from '@workbench-modules/codelab'
import { api } from '../../api'
import { CodeEditor } from '../../components/CodeEditor'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { Markdown } from '../../components/Markdown'
import { highlightLines, languageOfPath } from '../../components/highlightLines'
import { AIStatusCard } from '../../components/settings/AIStatusCard'
import { PaneSaveBar } from '../../components/settings/PaneSaveBar'
import { emitSettingsChanged, moduleSettingsTab, useShell } from '../context'
import { useFeatures } from '../features'
import { useLiveEvent } from '../live'
import { Dialog, Field, SettingRow, Switch } from '../../ui/forms'
import { Card, EmptyState, MeterBar, Notice, Page, PageHeader, Pill, Tag } from '../../ui/kit'
import { MOD_LABEL } from '../../ui/platform'
import { Widget } from '../../workbench/HomeWidgets'

let installed = false

export function installFlagshipCodelabHost() {
  if (installed) return
  installed = true

  configureCodelabRuntime({
    api,
    MOD_LABEL,
    moduleSettingsTab,
    emitSettingsChanged,
    useShell: useShell as any,
    useFeatures: useFeatures as any,
    useLiveEvent: useLiveEvent as any,
    highlightLines: highlightLines as any,
    languageOfPath,
    CodeEditor,
    GenerateCardsModal,
    Markdown,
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
    Tag,
    Widget,
  })
}

installFlagshipCodelabHost()
