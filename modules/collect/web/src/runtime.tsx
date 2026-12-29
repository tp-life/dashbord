import { useEffect, useRef } from 'react'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import { shellApi, useCapabilityAvailable, useShellChrome, type ShellApiInit } from '@workbench/shell'

/** 本地制卡请求限定当前入口可提供的来源，旧版回执缺少保存标记时不能认定已保存。 */
type GenerateCards = {
  req: { title: string; text: string; source_kind: 'collect'; source_id?: string; source_url?: string }
  res: { saved?: boolean }
}
interface PickAndAppendReq {
  markdown: string
  new_title?: string
  title?: string
  description?: string
}
type PickAndAppendRes = { saved: boolean; data?: unknown } | null

/*
 * The collect module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services come from @workbench/shell / @workbench/ui under the names the module's code uses.
 * Other modules (素材, 学习, 阅读 / 书架, 笔记) are reached through their frontend capabilities
 * (callCapability); without them the matching buttons are hidden or report the module is off.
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

// ---------------------------------------------------------------- module context and other modules

let collectCtx: WorkbenchModuleContext | null = null

/** Remembers collect's module context (set by setup) for code outside React's tree. */
export function bindCollectContext(ctx: WorkbenchModuleContext | null) {
  collectCtx = ctx
}

/** Collect's module context, null before setup ran (or after the module was switched off). */
export function getCollectContext(): WorkbenchModuleContext | null {
  return collectCtx
}

/** Calls another module's frontend capability; rejects with `offline` when it is not there. */
export function callCapability<Req, Res>(id: string, req: Req, offline: string, opts?: { timeoutMs?: number }): Promise<Res> {
  const ctx = collectCtx
  if (!ctx || !ctx.capabilities.isAvailable(id)) return Promise.reject(new Error(offline))
  return ctx.capabilities.call<Req, Res>(id, req, opts)
}

/** Whether another module's frontend capability is there (re-renders as modules come and go). */
export function useCapability(id: string): boolean {
  return useCapabilityAvailable(id, collectCtx || undefined)
}

export { SELECTION_PROMPTS, useSelectionToolbar, type SelectionAction } from '@workbench/ui'

export function openArticle(articleId: string) {
  void callCapability<RSS['rss.open_article.v1']['req'], unknown>('rss.open_article.v1', { article_id: articleId }, '阅读模块未启用').catch(() => {})
}

export const videoApi = {
  /** Creates the 转写学习 article for an item's video / audio (rss). */
  study: (collectItemId: string) =>
    callCapability<RSS['rss.study_collect_item.v1']['req'], RSS['rss.study_collect_item.v1']['res']>('rss.study_collect_item.v1', { collect_item_id: collectItemId }, '阅读模块未启用'),
}

/** Adds an item's EPUB / PDF to 书架 and opens it (rss). */
export function booksFromCollect(collectItemId: string) {
  return callCapability<RSS['rss.open_collect_book.v1']['req'], RSS['rss.open_collect_book.v1']['res']>('rss.open_collect_book.v1', { collect_item_id: collectItemId }, '书架模块未启用')
}

/** The reader's typography (rss), null when the reader is off. */
export function readerPrefs(): Promise<RSS['rss.reader_prefs.v1']['res'] | null> {
  return callCapability<RSS['rss.reader_prefs.v1']['req'], RSS['rss.reader_prefs.v1']['res']>('rss.reader_prefs.v1', {}, '').catch(() => null)
}

/** 转存到素材中心 (assets); the saved asset, or null when cancelled. */
export function saveToAssets(collectItemId: string, title: string) {
  return callCapability<Assets['assets.save_from_collect.v1']['req'], Assets['assets.save_from_collect.v1']['res']>(
    'assets.save_from_collect.v1',
    { collect_item_id: collectItemId, title },
    '素材模块未启用',
  )
}

/** 生成卡片 (practice): opens practice's dialog and closes when it does. */
export function GenerateCardsModal({ open, onClose, title, text, sourceKind, sourceId, sourceUrl }: {
  open: boolean
  onClose: () => void
  title: string
  text: string
  sourceKind: GenerateCards['req']['source_kind']
  sourceId?: string
  sourceUrl?: string
}) {
  const { notify } = useShellChrome()
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  useEffect(() => {
    if (!open) return
    let live = true
    callCapability<GenerateCards['req'], GenerateCards['res']>('practice.generate_cards.v1', { title, text, source_kind: sourceKind, source_id: sourceId, source_url: sourceUrl }, '学习模块未启用，无法生成卡片')
      .catch((e: Error) => notify(e.message, true))
      .finally(() => {
        if (live) closeRef.current()
      })
    return () => {
      live = false
    }
    // Opens once per open; the text is read when it opens.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])
  return null
}

/** Picks a note through 笔记 (notes.pick_and_append.v1) and appends the Markdown to it. */
export function appendToNote(markdown: string, newTitle: string, title: string, description: string): Promise<unknown> {
  return callCapability<PickAndAppendReq, PickAndAppendRes>(
    'notes.pick_and_append.v1',
    { markdown, new_title: newTitle, title, description },
    '笔记模块未开启：开启后才能把内容加入笔记',
    // The note picker waits for the user.
    { timeoutMs: 24 * 60 * 60 * 1000 },
  )
}

/** 收藏页使用的阅读和素材消息。仅传递公开标识，不取得提供者的私有记录。 */
type RSS = {
  'rss.open_article.v1': { req: { article_id: string } }
  'rss.study_collect_item.v1': { req: { collect_item_id: string }; res: { article_id: string } }
  'rss.open_collect_book.v1': { req: { collect_item_id: string }; res: { book_id: string } }
  'rss.reader_prefs.v1': { req: Record<string, never>; res: { font_size: number; width: 'normal' | 'wide' } }
}
type Assets = {
  'assets.save_from_collect.v1': { req: { collect_item_id: string; title: string }; res: { saved: { id: string; title: string } | null } }
}
