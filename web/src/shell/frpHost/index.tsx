import { configureFrpRuntime } from '@workbench-modules/frp/runtime'
import { api, formatBytes } from '../../api'
import { useEscape } from '../../hooks/useEscape'
import { startPolling } from '../../hooks/usePolling'
import { useShell } from '../context'
import { openDeployHost, openLink, useLiveEvent } from '../live'
import { isLocalHost } from '../../types'
import { PathPickButton } from '../../ui/PathPickButton'
import { copyText } from '../../ui/clipboard'
import { Switch } from '../../ui/forms'
import { Card, EmptyState, Notice, Page, PageHeader, Pill, RowMenu, Segmented, StatGrid, StatTile, Tag } from '../../ui/kit'
import { ModalShell } from '../../ui/modal'

let installed = false

export function installFlagshipFrpHost() {
  if (installed) return
  installed = true
  configureFrpRuntime({
    Card,
    EmptyState,
    ModalShell,
    Notice,
    Page,
    PageHeader,
    PathPickButton,
    Pill,
    RowMenu,
    Segmented,
    StatGrid,
    StatTile,
    Switch,
    Tag,
    api,
    copyText,
    formatBytes,
    isLocalHost,
    openDeployHost,
    openLink,
    startPolling,
    useEscape,
    useLiveEvent,
    useShell,
  })
}

installFlagshipFrpHost()
