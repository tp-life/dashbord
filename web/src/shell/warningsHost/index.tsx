import { configureWarningsRuntime } from '@workbench-modules/warnings/runtime'
import { api } from '../../api'
import { useShell } from '../context'
import { useFeatures } from '../features'
import { useLiveEvent } from '../live'
import { Dialog, Field } from '../../ui/forms'
import { EmptyState, Notice, Pill, Segmented, Tag } from '../../ui/kit'
import { Widget } from '../../workbench/HomeWidgets'

let installed = false

export function installFlagshipWarningsHost() {
  if (installed) return
  installed = true
  configureWarningsRuntime({
    api,
    useShell,
    useFeatures,
    useLiveEvent,
    Widget,
    Dialog,
    Field,
    EmptyState,
    Notice,
    Pill,
    Segmented,
    Tag,
  })
}

installFlagshipWarningsHost()
