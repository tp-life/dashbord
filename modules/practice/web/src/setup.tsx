import { Sparkles } from 'lucide-react'
import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'

interface NotesSlashRunMeta {
  noteId: string
  noteTitle: string
  selectionText?: string
  getMarkdown: () => string
}

interface NotesPagePayload {
  noteId: string
  title: string
  getSelectionText: () => string
  getMarkdown: () => string
}
import type { PracticeFrontendCapabilities as Caps } from './contract'
import { practiceManifest } from './manifest'

// Loaded when cards are first generated, not with the entry chunk.
const GenerateCardsModal = lazyComponent(() => import('./GenerateCardsModal').then((m) => m.GenerateCardsModal))

let practiceCtx: WorkbenchModuleContext | null = null

/** practice's module context (null outside a v2 shell). */
export function getPracticeContext(): WorkbenchModuleContext | null {
  return practiceCtx
}

/**
 * 学习's frontend registration: 生成知识卡片 from a note, in the slash menu (notes.editor.slash) and the
 * note's more menu (notes.page.menu), 生成卡片 on a hot item (hot.item.actions), the dialog for
 * 阅读 / 收藏 / 源码 (practice.generate_cards.v1), and the slot 源码 renders its views into.
 */
export function setupPractice(ctx: WorkbenchModuleContext): CleanupFn {
  practiceCtx = ctx
  const open = (c: WorkbenchModuleContext, req: { title: string; text: string; noteId: string }) =>
    c.ui.openModal({
      title: '生成知识卡片',
      chromeless: true,
      render: ({ close }) => <GenerateCardsModal open onClose={close} title={req.title} text={req.text} sourceKind="note" sourceId={req.noteId} />,
    })
  type Gen = Caps['practice.generate_cards.v1']
  const cleanups: CleanupFn[] = [
    ...(practiceManifest.slots || []).map((s) => ctx.slots.declareSlot(s)),
    ctx.capabilities.provide<Gen['req'], Gen['res']>('practice.generate_cards.v1', (req) =>
      new Promise((resolve) => {
        // 用户关闭弹窗不代表已保存。只有写入方确认全部成功，才向调用者报告完成。
        let saved = false
        ctx.ui.openModal({
          title: '生成知识卡片',
          chromeless: true,
          onClose: () => resolve({ saved }),
          render: ({ close }) => (
            <GenerateCardsModal open onClose={close} onSaved={() => {saved=true}} title={req.title} text={req.text} sourceKind={req.source_kind} sourceId={req.source_id} sourceUrl={req.source_url} />
          ),
        })
      }),
    ),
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
  return () => {
    cleanups.forEach((fn) => fn())
    practiceCtx = null
  }
}

/** 热点操作只接收用户当前打开的条目和选定制卡文本。 */
type HotItemPayload = { clusterId: string; title: string; url: string; text: string }
