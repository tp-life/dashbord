import { configureCodelabRuntime } from '@workbench-modules/codelab/runtime'
import { api } from '../../api'
import { GenerateCardsModal } from '../../components/GenerateCardsModal'
import { Markdown } from '../../components/Markdown'
import { AIStatusCard } from '../../components/settings/AIStatusCard'
import { PaneSaveBar } from '../../components/settings/PaneSaveBar'
import { emitSettingsChanged, moduleSettingsTab, useShell } from '../context'
import { useFeatures } from '../features'
import { useLiveEvent } from '../live'
import { Dialog, Field, SettingRow, Switch } from '../../ui/forms'
import { Card, EmptyState, MeterBar, Notice, Page, PageHeader, Pill, Tag } from '../../ui/kit'
import { lazyComponent } from '../../ui/lazyComponent'
import { MOD_LABEL } from '../../ui/platform'
import { Widget } from '../../workbench/HomeWidgets'

// The editor and highlight.js load on demand, not with the entry chunk.
const CodeEditor = lazyComponent(() => import('../../components/CodeEditor').then((m) => m.CodeEditor))

/**
 * Hands the repo reader its code highlighting (highlight.js). Awaited before the reader's code loads (see
 * practiceHost), the only place that highlights through the runtime.
 */
export function loadCodelabHighlighting(): Promise<void> {
  return import('../../components/highlightLines').then(({ highlightLines, languageOfPath }) =>
    configureCodelabRuntime({ highlightLines: highlightLines as any, languageOfPath }),
  )
}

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
