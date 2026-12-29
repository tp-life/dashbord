import { BookmarkPlus } from 'lucide-react'
import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'

/** 消费侧最小选区载荷，避免跨模块导入 notes/contract。 */
interface NotesSelectionPayload {
  text: string
  noteId?: string
  noteTitle?: string
  locked?: boolean
}
import type { CollectFrontendCapabilities as Caps } from './contract'
import { bindCollectContext } from './runtime'

/** The API client loads with the first action (it is not part of the startup chunk). */
const api = () => import('./api')

// Loaded with the first note that shows or inserts a collect block, not with the entry chunk.
const CollectNoteBlock = lazyComponent(() => import('./NoteBlocks').then((m) => m.CollectNoteBlock))
const CollectPickerPanel = lazyComponent(() => import('./NoteBlocks').then((m) => m.CollectPickerPanel))
// Loaded with the reader view that shows them.
const CollectButton = lazyComponent(() => import('./Button').then((m) => m.CollectButton))
const CollectedMark = lazyComponent(() => import('./Button').then((m) => m.CollectedMark))
const StarredList = lazyComponent(() => import('./StarredList').then((m) => m.StarredList))

const COLLECT_ID_RE = /^[A-Za-z0-9_-]{8,64}$/

/**
 * 收藏's frontend registration: embeds collect items in notes (`<div data-collect="<id>"></div>`,
 * notes.content.block), offers the /收藏 picker (notes.editor.slash) and 收藏为摘抄 on a selection
 * (notes.editor.selection), and 收藏 on a hot item (hot.item.actions). Nothing here imports those
 * modules' code; with them off nothing is shown.
 */
export function setupCollect(ctx: WorkbenchModuleContext): CleanupFn {
  bindCollectContext(ctx)
  const provide = <K extends keyof Caps>(id: K, fn: (req: Caps[K]['req']) => Promise<Caps[K]['res']>) =>
    ctx.capabilities.provide<Caps[K]['req'], Caps[K]['res']>(id, fn as any)
  const saved = (id: string, message: string) =>
    api().then(({ openCollectItem }) => ctx.ui.toast({ tone: 'ok', message, actionLabel: '加标签/备注', onAction: () => openCollectItem(id) }))
  const cleanups: CleanupFn[] = [
    provide('collect.open_item.v1', async ({ id }) => {
      ;(await api()).openCollectItem(id)
      return {}
    }),
    provide('collect.lookup_rss.v1', async ({ article_ids }) => (await api()).collectApi.lookupRSS(article_ids)),
    provide('collect.toggle_rss_article.v1', async ({ article_id }) => {
      const { collectApi, collectLookup, openCollectItem } = await api()
      const known = collectLookup.rss(article_id) || (await collectApi.lookupRSS([article_id])).found[article_id]
      if (known) {
        openCollectItem(known)
        return { item_id: known, created: false }
      }
      const r = await collectApi.fromRSS(article_id)
      collectLookup.setRSS(article_id, r.item.id)
      void saved(r.item.id, '已收藏')
      return { item_id: r.item.id, created: true }
    }),
    provide('collect.save_excerpt.v1', async (req) => {
      const { collectApi } = await api()
      const r = req.article_id
        ? await collectApi.fromRSSExcerpt(req.article_id, { content: req.content, note: req.note })
        : await collectApi.create({ kind: 'text', title: req.title, content: req.content, note: req.note, source: req.source, source_label: req.source_label, meta: req.meta as Record<string, any> | undefined })
      void saved(r.item.id, '已添加到收藏')
      return { item_id: r.item.id }
    }),
    ctx.slots.contributePanel<RSSArticlePayload>({
      id: 'collect.rss-button',
      contributorId: 'collect',
      target: 'rss.reader.actions',
      title: '收藏',
      render: ({ payload }) => <CollectButton rssArticleId={payload.article_id} className={payload.className || 'ui-icon-btn'} />,
    }),
    ctx.slots.contributePanel<RSSArticlePayload>({
      id: 'collect.rss-mark',
      contributorId: 'collect',
      target: 'rss.article.marks',
      title: '已收藏',
      render: ({ payload }) => <CollectedMark rssArticleId={payload.article_id} />,
    }),
    ctx.slots.contributePanel<RSSCollectedListPayload>({
      id: 'collect.rss-list',
      contributorId: 'collect',
      target: 'rss.collected.list',
      title: '收藏',
      render: ({ payload }) => <StarredList activeArticleId={payload.active_article_id} openArticle={payload.openArticle} />,
    }),
    ctx.slots.contributeBlock<{ id: string }>({
      id: 'collect.note-block',
      contributorId: 'collect',
      target: 'notes.content.block',
      dataAttr: 'data-collect',
      parseAttrs: (raw) => (COLLECT_ID_RE.test(raw['data-collect'] || '') ? { id: raw['data-collect'] } : null),
      serializeAttrs: (a) => ({ 'data-collect': a.id }),
      serializeMarkdown: (a) => `<div data-collect="${a.id}"></div>`,
      render: CollectNoteBlock,
      fallbackText: (a) => `收藏引用：${a.id}（收藏未开启）`,
    }),
    ctx.slots.contributeSlash({
      id: 'collect.embed',
      contributorId: 'collect',
      target: 'notes.editor.slash',
      title: '收藏',
      hint: '从收藏里选一条，嵌入为卡片（随收藏更新）',
      icon: BookmarkPlus,
      keywords: 'collect bookmark favorite sc shoucang 收藏 书签 摘抄 引用',
      group: '媒体与引用',
      run: (ins) => ins.openPopover(({ close }) => <CollectPickerPanel onPick={(id) => ins.insertBlock('data-collect', { id })} onClose={close} />),
    }),
    ctx.slots.contributeAction<NotesSelectionPayload>({
      id: 'collect.excerpt',
      contributorId: 'collect',
      target: 'notes.editor.selection',
      label: '收藏为摘抄',
      icon: 'bookmark',
      when: (p) => !!p?.text?.trim() && !p.locked,
      run: (p, c) => {
        api()
          .then(async ({ collectApi, openCollectItem }) => {
            const r = await collectApi.create({ kind: 'text', content: p.text.trim(), source: p.noteId ? `note:${p.noteId}` : 'manual', source_label: p.noteTitle || '笔记', allow_dup: true })
            c.ui.toast({ tone: 'ok', message: '已收藏为摘抄', actionLabel: '加标签/备注', onAction: () => openCollectItem(r.item.id) })
          })
          .catch((e: Error) => c.ui.toast({ tone: 'error', message: `收藏失败：${e.message}` }))
      },
    }),
    ctx.slots.contributeAction<HotItemPayload>({
      id: 'collect.hot-item',
      contributorId: 'collect',
      target: 'hot.item.actions',
      label: '收藏',
      icon: 'bookmark',
      when: (p) => !!p?.url,
      // The hot:<id> source converges on one item: collecting again opens the existing one.
      run: async (p, c) => {
        const { collectApi, collectLookup, openCollectItem } = await api()
        const source = `hot:${p.clusterId}`
        const r = await collectApi.create({ kind: 'link', url: p.url, title: p.title, content: p.desc, source, source_label: p.sourceLabel, fetch_meta: !p.title, allow_dup: true })
        collectLookup.setSource(source, r.item.id)
        c.ui.toast({ tone: 'ok', message: r.existed ? '已在收藏中' : '已收藏', actionLabel: '加标签/备注', onAction: () => openCollectItem(r.item.id) })
      },
    }),
  ]
  return () => {
    cleanups.forEach((fn) => fn())
    bindCollectContext(null)
  }
}

/** 收藏操作消费的插槽参数，阅读和热点的界面实现由各自提供方维护。 */
type HotItemPayload = { clusterId: string; title: string; url: string; desc: string; sourceLabel: string }
type RSSArticlePayload = { article_id: string; className?: string }
type RSSCollectedListPayload = {
  active_article_id: string
  openArticle: (articleId: string, options: { video: boolean }) => void
}
