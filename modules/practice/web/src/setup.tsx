import { Sparkles } from 'lucide-react'
import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { NotesPagePayload, NotesSlashRunMeta } from '@workbench-modules/notes/contract'
import type { HotItemPayload } from '@workbench-modules/hot/contract'

// Loaded when cards are first generated, not with the entry chunk.
const GenerateCardsModal = lazyComponent(() => import('./GenerateCardsModal').then((m) => m.GenerateCardsModal))

/**
 * 学习's frontend registration: 生成知识卡片 from a note, in the slash menu (notes.editor.slash) and the
 * note's more menu (notes.page.menu), and 生成卡片 on a hot item (hot.item.actions). 阅读, 收藏 and 源码
 * still get the dialog through the distribution's integrations.
 */
export function setupPractice(ctx: WorkbenchModuleContext): CleanupFn {
  const open = (c: WorkbenchModuleContext, req: { title: string; text: string; noteId: string }) =>
    c.ui.openModal({
      title: '生成知识卡片',
      chromeless: true,
      render: ({ close }) => <GenerateCardsModal open onClose={close} title={req.title} text={req.text} sourceKind="note" sourceId={req.noteId} />,
    })
  const cleanups: CleanupFn[] = [
    ctx.slots.contributeSlash({
      id: 'practice.cards',
      contributorId: 'practice',
      target: 'notes.editor.slash',
      title: '生成知识卡片',
      hint: '用 AI 从当前内容提炼候选复习卡片',
      icon: Sparkles,
      keywords: 'card flashcard anki kapian 卡片 知识卡片 复习',
      group: '引用与协作',
      run: (ins, c) => {
        const meta = ins.meta as NotesSlashRunMeta
        open(c, { title: meta.noteTitle, text: meta.selectionText || meta.getMarkdown(), noteId: meta.noteId })
      },
    }),
    ctx.slots.contributeAction<NotesPagePayload>({
      id: 'practice.cards',
      contributorId: 'practice',
      target: 'notes.page.menu',
      label: '生成知识卡片',
      icon: 'layers',
      run: (p, c) => {
        const sel = p.getSelectionText()
        open(c, { title: p.title, text: sel.length > 10 ? sel : p.getMarkdown(), noteId: p.noteId })
      },
    }),
    ctx.slots.contributeAction<HotItemPayload>({
      id: 'practice.hot-cards',
      contributorId: 'practice',
      target: 'hot.item.actions',
      label: '生成卡片',
      icon: 'sparkles',
      run: (p, c) => {
        c.ui.openModal({
          title: '生成知识卡片',
          chromeless: true,
          render: ({ close }) => <GenerateCardsModal open onClose={close} title={p.title} text={p.text} sourceKind="hot" sourceId={p.clusterId} sourceUrl={p.url || undefined} />,
        })
      },
    }),
  ]
  return () => cleanups.forEach((fn) => fn())
}
