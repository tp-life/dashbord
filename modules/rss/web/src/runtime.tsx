import type { ComponentType } from 'react'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import { Tag as BaseTag } from '@workbench/ui'
import { shellApi, type ShellApiInit } from '@workbench/shell'

/*
 * The reader module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services come from @workbench/shell / @workbench/ui under the names the module's code uses.
 * Cross-module pieces (collect buttons and lookups, practice cards, the audio dock's episode card,
 * 稍后看, the EPUB engine) are integrations the distribution supplies with
 * configureRSSIntegrations; without them the matching UI renders nothing.
 */

export {
  COPY_FAILED,
  Card,
  Dialog,
  EmptyState,
  Field,
  Notice,
  PaneSaveBar,
  Pill,
  SearchField,
  Segmented,
  Switch,
  Tag,
  Widget,
  copyText,
  fmtAgo,
  formatTime,
  useMediaQuery,
} from '@workbench/ui'
export {
  AIStatusCard,
  ShellLayout,
  ShellSlotActionBar as SlotActionBar,
  ShellSlotCardHost as SlotCardHost,
  aiApi,
  claimMediaPlayback,
  emitSettingsChanged,
  moduleSettingsTab,
  onOtherMediaPlay,
  reportVoiceActive,
  streamEvents,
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
  type AIMessage,
  type APIToken,
  type ShellCommand as CommandItem,
  type ShellCommandSearch as CommandSearch,
  type VideoPlatform,
  type VideoTrack,
} from '@workbench/shell'

export type ApiRequestInit = ShellApiInit

export function api<T = any>(path: string, init?: ShellApiInit): Promise<T> {
  return shellApi<T>(path, init)
}

// ---------------------------------------------------------------- integrations

export interface CollectItem {
  id: string
  title: string
  url: string
  kind?: string
  content?: string
  note?: string
  source: string
  source_label: string
  meta?: Record<string, any>
  tag_ids: string[]
  created_at?: string
  [key: string]: any
}

export interface CollectLookupApi {
  subscribe: (l: () => void) => () => boolean
  source: (src: string) => string | null | undefined
  rss: (articleId: string) => string | null | undefined
  setSource: (src: string, id: string | null) => void
  setRSS: (articleId: string, id: string | null) => void
  invalidate: () => void
}

/** 稍后看 (the distribution's later list of articles and episodes). */
export interface ViewLaterApi {
  items: any[]
  count: number
  isLater: (articleId: string) => boolean
  toggleLater: (articleId: string, label?: string) => Promise<void>
}

export interface RSSIntegrations {
  // 收藏 (collect)
  collectApi?: Record<string, (...args: any[]) => Promise<any>>
  collectLookup?: CollectLookupApi
  openCollectItem?: (id: string) => void
  resolveRSSArticle?: (it: Pick<CollectItem, 'id' | 'source'>) => Promise<string | null>
  hostOf?: (url: string) => string
  itemTitle?: (item: any) => string
  excerptPlain?: (item: any) => string
  useCollectTags?: () => any[]
  CollectButton?: ComponentType<any>
  CollectedMark?: ComponentType<any>
  TagChip?: ComponentType<any>
  /** 生成卡片 (practice). */
  GenerateCardsModal?: ComponentType<any>
  /** 稍后看. */
  useViewLater?: () => ViewLaterApi
  /** The EPUB engine (foliate-js) of the books shelf. */
  loadFoliate?: () => Promise<{ makeBook: any; Overlayer: any }>
}

const integ: RSSIntegrations = {}

export function configureRSSIntegrations(patch: RSSIntegrations) {
  Object.assign(integ, patch)
}

const noLater: ViewLaterApi = { items: [], count: 0, isLater: () => false, toggleLater: async () => {} }
const noLaterHook = () => noLater

export function useViewLater(): ViewLaterApi {
  return (integ.useViewLater || noLaterHook)()
}

export const collectApi: Record<string, (...args: any[]) => Promise<any>> = new Proxy({} as Record<string, (...args: any[]) => Promise<any>>, {
  get(_target, prop: string) {
    return integ.collectApi?.[prop] ?? (() => Promise.resolve(null))
  },
})

export const collectLookup: CollectLookupApi = {
  subscribe: (l) => (integ.collectLookup ? integ.collectLookup.subscribe(l) : () => false),
  source: (src) => integ.collectLookup?.source(src),
  rss: (articleId) => integ.collectLookup?.rss(articleId),
  setSource: (src, id) => integ.collectLookup?.setSource(src, id),
  setRSS: (articleId, id) => integ.collectLookup?.setRSS(articleId, id),
  invalidate: () => integ.collectLookup?.invalidate(),
}

export function openCollectItem(id: string) {
  integ.openCollectItem?.(id)
}

export function resolveRSSArticle(it: Pick<CollectItem, 'id' | 'source'>): Promise<string | null> {
  return integ.resolveRSSArticle ? integ.resolveRSSArticle(it) : Promise.resolve(null)
}

export function hostOf(url: string): string {
  if (integ.hostOf) return integ.hostOf(url)
  try {
    return url ? new URL(url).hostname : ''
  } catch {
    return ''
  }
}

export function itemTitle(item: any): string {
  return integ.itemTitle ? integ.itemTitle(item) : item?.title || item?.url || ''
}

export function excerptPlain(item: any): string {
  return integ.excerptPlain ? integ.excerptPlain(item) : String(item?.content || '').slice(0, 240)
}

const noTags = () => [] as any[]

export function useCollectTags(): any[] {
  return (integ.useCollectTags || noTags)()
}

export async function loadFoliate(): Promise<{ makeBook: any; Overlayer: any }> {
  if (integ.loadFoliate) return integ.loadFoliate()
  throw new Error('EPUB 渲染引擎未配置')
}

export function GenerateCardsModal(props: any) {
  const C = integ.GenerateCardsModal
  return C ? <C {...props} /> : null
}

export function CollectButton(props: any) {
  const C = integ.CollectButton
  return C ? <C {...props} /> : null
}

export function CollectedMark(props: any) {
  const C = integ.CollectedMark
  return C ? <C {...props} /> : null
}

export function TagChip(props: any) {
  const C = integ.TagChip
  return C ? <C {...props} /> : <BaseTag>{props.tag?.name || props.name || ''}</BaseTag>
}

// ---------------------------------------------------------------- module context

let rssCtx: WorkbenchModuleContext | null = null

/** Remembers the reader's module context (set by setup) for code outside React's tree. */
export function bindRSSContext(ctx: WorkbenchModuleContext | null) {
  rssCtx = ctx
}

/** The reader's module context, null before setup ran (or after the module was switched off). */
export function getRSSContext(): WorkbenchModuleContext | null {
  return rssCtx
}
