import type { ComponentType, ReactNode } from 'react'
import { shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The collect module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services come from @workbench/shell / @workbench/ui under the names the module's code uses.
 * Cross-module pieces (save to assets, cards, companion, reader, books, extension scopes) are
 * integrations the distribution supplies with configureCollectIntegrations; without them the
 * matching buttons render nothing.
 */

export {
  COPY_FAILED,
  Card,
  Dialog,
  Drawer,
  EmptyState,
  Field,
  Notice,
  Page,
  PageHeader,
  RowMenu,
  SearchField,
  Segmented,
  SettingRow,
  Switch,
  Toolbar,
  Widget,
  copyText,
  formatBytes,
  formatTime,
} from '@workbench/ui'
export {
  ShellLayout,
  ShellSidebarNav as SidebarNav,
  ShellSlotActionBar as SlotActionBar,
  emitSettingsChanged,
  locationEvent,
  moduleSettingsTab,
  openLink,
  streamSSE,
  tokenApi,
  useAudioPlayer,
  useFeatures,
  useLiveEvent,
  useRegisterShellCommands as useRegisterCommands,
  useRegisterShellSearch as useRegisterSearch,
  useSettingsChanged,
  useShellChrome as useShell,
  useVideoPlayer,
  writeHash,
  type APIToken,
  type ShellCommand as CommandItem,
  type SidebarNavItem as NavItem,
} from '@workbench/shell'

export type ApiRequestInit = ShellApiInit

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}

// ---------------------------------------------------------------- integrations

export interface ExtensionScopeDef {
  scope: string
  label: string
  hint: string
  feature: string
  later?: boolean
}

export interface SelectionAction {
  label: string
  icon?: ComponentType<{ size?: number; className?: string }>
  run: (text: string, range?: Range) => void
}

export interface CollectIntegrations {
  /** 存入素材 (assets). */
  SaveFromCollectModal?: ComponentType<{ collectItemId: string; title: string; onClose: () => void; onSaved?: (saved: any) => void; onNotify?: any; [key: string]: any }>
  /** 生成卡片 (practice). */
  GenerateCardsModal?: ComponentType<any>
  /** Reading companion (rss). */
  CompanionPanel?: ComponentType<any>
  SELECTION_PROMPTS?: { translate: string; explain: string; [key: string]: string }
  useSelectionToolbar?: (actions: SelectionAction[] | ((text: string) => SelectionAction[])) => { attach: (el: HTMLElement | null) => void; toolbar: ReactNode }
  openArticle?: (id: string) => void
  booksFromCollect?: (itemId: string) => Promise<{ book: { id: string } }>
  videoApi?: { study: (body: any) => Promise<any> }
  rssApi?: { settings: () => Promise<any> }
  /** Scopes the browser extension may hold. */
  EXTENSION_SCOPES?: ExtensionScopeDef[]
  extensionScopeLabel?: (scope: string) => string | undefined
}

const integ: CollectIntegrations = {}

export function configureCollectIntegrations(patch: CollectIntegrations) {
  Object.assign(integ, patch)
}

export function SaveFromCollectModal(props: { collectItemId: string; title: string; onClose: () => void; onSaved?: (saved: any) => void; onNotify?: any; [key: string]: any }) {
  const C = integ.SaveFromCollectModal
  return C ? <C {...props} /> : null
}

export function GenerateCardsModal(props: any) {
  const C = integ.GenerateCardsModal
  return C ? <C {...props} /> : null
}

export function CompanionPanel(props: any) {
  const C = integ.CompanionPanel
  return C ? <C {...props} /> : null
}

export const SELECTION_PROMPTS = {
  get translate() {
    return integ.SELECTION_PROMPTS?.translate || '请将这段内容翻译成简体中文。'
  },
  get explain() {
    return integ.SELECTION_PROMPTS?.explain || '请简明解释这段内容的核心含义。'
  },
}

const noSelectionToolbar = () => ({ attach: () => {}, toolbar: null as ReactNode })

export function useSelectionToolbar(actions: SelectionAction[] | ((text: string) => SelectionAction[])) {
  return (integ.useSelectionToolbar || noSelectionToolbar)(actions)
}

export function openArticle(id: string) {
  integ.openArticle?.(id)
}

export async function booksFromCollect(itemId: string): Promise<{ book: { id: string } }> {
  if (integ.booksFromCollect) return integ.booksFromCollect(itemId)
  throw new Error('书架模块未启用')
}

export const videoApi = {
  study: (body: any) => (integ.videoApi ? integ.videoApi.study(body) : Promise.reject(new Error('阅读模块未启用'))),
}

export const rssApi = {
  settings: () => (integ.rssApi ? integ.rssApi.settings() : Promise.resolve({})),
}

export function getExtensionScopes(): ExtensionScopeDef[] {
  return integ.EXTENSION_SCOPES || []
}

export function extensionScopeLabel(scope: string): string | undefined {
  return integ.extensionScopeLabel?.(scope)
}
