import { useEffect, useRef } from 'react'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import { shellApi, useCapabilityAvailable, useHostLater, useShellChrome, useSlotPanels, type ShellApiInit } from '@workbench/shell'
import type { RSSSlotId } from './contract'

/** 本地制卡请求限定当前入口可提供的来源，旧版回执缺少保存标记时不能认定已保存。 */
type GenerateCards = {
  req: { title: string; text: string; source_kind: 'rss' | 'video' | 'manual'; source_id?: string; source_url?: string }
  res: { saved?: boolean }
}

/*
 * The reader module's view of the shell (module contract v2, docs/plans/shell-convergence.md C4):
 * shell services come from @workbench/shell / @workbench/ui under the names the module's code uses.
 * Other modules (收藏, 学习, 笔记) are reached through their frontend capabilities (callCapability)
 * and contribute to the reader's slots (contract.ts); 稍后看 is the distribution's (useHostLater).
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

// ---------------------------------------------------------------- other modules

/**
 * The distribution's 稍后看 list (configured on the shell's media docks); nothing is later without it.
 */
export function useViewLater() {
  return useHostLater()
}

/** Calls another module's frontend capability; rejects with `offline` when it is not there. */
export function callCapability<Req, Res>(id: string, req: Req, offline: string, opts?: { timeoutMs?: number }): Promise<Res> {
  const ctx = rssCtx
  if (!ctx || !ctx.capabilities.isAvailable(id)) return Promise.reject(new Error(offline))
  return ctx.capabilities.call<Req, Res>(id, req, opts)
}

/** Whether another module's frontend capability is there (re-renders as modules come and go). */
export function useCapability(id: string): boolean {
  return useCapabilityAvailable(id, rssCtx || undefined)
}

/** 阅读侧只消费公开收藏能力的标识与回执，不依赖收藏的展示模型。 */
type CollectCaps = {
  'collect.open_item.v1': { req: { id: string } }
  'collect.toggle_rss_article.v1': { req: { article_id: string }; res: { item_id: string; created: boolean } }
  'collect.lookup_rss.v1': { req: { article_ids: string[] }; res: { found: Record<string, string> } }
  'collect.save_excerpt.v1': {
    req: { content: string; article_id?: string; title?: string; note?: string; source?: string; source_label?: string; meta?: Record<string, unknown> }
    res: { item_id: string }
  }
}

/** 收藏 (collect) is there to save articles and passages to. */
export function useCollectOn(): boolean {
  return useCapability('collect.save_excerpt.v1')
}

/** Opens a 收藏 item. */
export function openCollectItem(id: string) {
  void callCapability<CollectCaps['collect.open_item.v1']['req'], unknown>('collect.open_item.v1', { id }, '收藏未开启').catch(() => {})
}

/** 收藏 on an article (opens the item when it is already collected); 收藏 confirms with a toast. */
export function toggleCollectArticle(articleId: string) {
  return callCapability<CollectCaps['collect.toggle_rss_article.v1']['req'], CollectCaps['collect.toggle_rss_article.v1']['res']>(
    'collect.toggle_rss_article.v1',
    { article_id: articleId },
    '收藏未开启',
  )
}

/** Saves a passage to 收藏 (of an article with article_id); 收藏 confirms with a toast. */
export function saveExcerpt(req: CollectCaps['collect.save_excerpt.v1']['req']) {
  return callCapability<CollectCaps['collect.save_excerpt.v1']['req'], CollectCaps['collect.save_excerpt.v1']['res']>('collect.save_excerpt.v1', req, '收藏未开启')
}

/** Which of these articles are collected (article id → item id); empty without 收藏. */
export function lookupCollected(articleIds: string[]): Promise<Record<string, string>> {
  return callCapability<CollectCaps['collect.lookup_rss.v1']['req'], CollectCaps['collect.lookup_rss.v1']['res']>('collect.lookup_rss.v1', { article_ids: articleIds }, '').then(
    (r) => r.found || {},
    () => ({}),
  )
}

/** What other modules contribute to one of the reader's panel slots (contract.ts), in order. */
export function useReaderSlot<P>(slot: RSSSlotId, payload?: P) {
  return useSlotPanels<P>(slot, payload)
}

/** Renders every contribution to a reader slot with this payload. */
export function ReaderSlot<P>({ slot, payload }: { slot: RSSSlotId; payload: P }) {
  const panels = useReaderSlot<P>(slot, payload)
  return (
    <>
      {panels.map((p) => {
        const Render = p.render
        return <Render key={p.id} payload={payload} ctx={undefined as any} />
      })}
    </>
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
