import { configureDevtoolsRuntime } from '@workbench-modules/devtools/runtime'
import { api, AUTH_LOST_EVENT, formatBytes, wsUrl } from '../../api'
import { ShellLayout } from '../Layout'
import { useRegisterCommands, useShell } from '../context'
import { writeHash } from '../hash'
import { useLiveEvent } from '../live'
import { copyText } from '../../ui/clipboard'
import { Dialog, Field, SettingRow, Switch } from '../../ui/forms'
import { Notice, Pill, RowMenu, Segmented, Tag } from '../../ui/kit'

let installed = false

export function installFlagshipDevtoolsHost() {
  if (installed) return
  installed = true

  configureDevtoolsRuntime({
    api,
    formatBytes,
    wsUrl,
    authLostEvent: AUTH_LOST_EVENT,
    useShell,
    useLiveEvent,
    useRegisterCommands,
    writeHash: (m, t = '') => writeHash(m, t),
    copyText,
    ShellLayout,
    Dialog,
    Field,
    Switch,
    SettingRow,
    Notice,
    Pill,
    RowMenu,
    Segmented,
    Tag,
  })
}

installFlagshipDevtoolsHost()
