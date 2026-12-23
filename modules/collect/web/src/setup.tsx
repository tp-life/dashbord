import { BookmarkPlus } from 'lucide-react'
import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { NotesSelectionPayload } from '@workbench-modules/notes/contract'
import type { HotItemPayload } from '@workbench-modules/hot/contract'

/** The API client loads with the first action (it is not part of the startup chunk). */
const api = () => import('./api')

// Loaded with the first note that shows or inserts a collect block, not with the entry chunk.
const CollectNoteBlock = lazyComponent(() => import('./NoteBlocks').then((m) => m.CollectNoteBlock))
const CollectPickerPanel = lazyComponent(() => import('./NoteBlocks').then((m) => m.CollectPickerPanel))

const COLLECT_ID_RE = /^[A-Za-z0-9_-]{8,64}$/

/**
 * 收藏's frontend registration: embeds collect items in notes (`<div data-collect="<id>"></div>`,
 * notes.content.block), offers the /收藏 picker (notes.editor.slash) and 收藏为摘抄 on a selection
 * (notes.editor.selection), and 收藏 on a hot item (hot.item.actions). Nothing here imports those
 * modules' code; with them off nothing is shown.
 */
export function setupCollect(ctx: WorkbenchModuleContext): CleanupFn {
  const cleanups: CleanupFn[] = [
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
  return () => cleanups.forEach((fn) => fn())
}
