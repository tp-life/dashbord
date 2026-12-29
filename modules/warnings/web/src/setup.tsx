import { ShieldAlert } from 'lucide-react'
import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'

interface NotesSlashRunMeta {
  noteId?: string
  selectionText?: string
}

/** The API client loads with the first action (it is not part of the startup chunk). */
const api = () => import('./api')

// Loaded with the first note that shows or inserts a warning block, not with the entry chunk.
const WarningNoteBlock = lazyComponent(() => import('./NoteBlocks').then((m) => m.WarningNoteBlock))
const WarningEditorModal = lazyComponent(() => import('./WarningsUI').then((m) => m.WarningEditorModal))

const WARNING_ID_RE = /^[A-Za-z0-9_-]{8,64}$/

/**
 * 警示's frontend registration: embeds a live warning card in notes (`<div data-warning="<id>"></div>`,
 * notes.content.block) and creates one from the slash menu (notes.editor.slash). Removing the block
 * offers to delete the warning or keep it as a standalone one.
 */
export function setupWarnings(ctx: WorkbenchModuleContext): CleanupFn {
  const cleanups: CleanupFn[] = [
    ctx.slots.contributeBlock<{ id: string }>({
      id: 'warnings.note-block',
      contributorId: 'warnings',
      target: 'notes.content.block',
      dataAttr: 'data-warning',
      parseAttrs: (raw) => (WARNING_ID_RE.test(raw['data-warning'] || '') ? { id: raw['data-warning'] } : null),
      serializeAttrs: (a) => ({ 'data-warning': a.id }),
      serializeMarkdown: (a) => `<div data-warning="${a.id}"></div>`,
      render: WarningNoteBlock,
      fallbackText: (a) => `警示引用：${a.id}（警示未开启）`,
      removal: {
        message: '已移除警示块。',
        actions: [
          {
            label: '同时删除警示',
            danger: true,
            run: async (a) => {
              await (await api()).warningsApi.remove(a.id, true)
              return '已同时删除该警示'
            },
          },
          {
            label: '保留为独立警示',
            run: async (a) => {
              await (await api()).warningsApi.detach(a.id)
              return '已保留为首页独立警示'
            },
          },
        ],
      },
    }),
    ctx.slots.contributeSlash({
      id: 'warnings.create',
      contributorId: 'warnings',
      target: 'notes.editor.slash',
      title: '警示',
      hint: '创建一条自我警示并嵌入警示块（同步显示到首页）',
      icon: ShieldAlert,
      keywords: 'warning alert jingshi 警示 提醒 自我警示',
      group: '引用与协作',
      // Encrypted notes stay encrypted: a warning would copy their text into plaintext.
      when: (meta) => !meta?.locked,
      run: (ins, c) => {
        const meta = ins.meta as Partial<NotesSlashRunMeta>
        c.ui.openModal({
          title: '新建警示',
          chromeless: true,
          render: ({ close }) => (
            <WarningEditorModal sourceNoteId={meta.noteId} defaultText={meta.selectionText || ''} onClose={close} onSaved={(w: { id: string }) => ins.insertBlock('data-warning', { id: w.id })} />
          ),
        })
      },
    }),
  ]
  return () => cleanups.forEach((fn) => fn())
}
