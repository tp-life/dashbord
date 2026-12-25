import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { CodelabDiagramPayload } from '@workbench-modules/codelab/contract'
import type { NotesFrontendCapabilities, NotesSlotId, PickAndAppendRes } from './contract'
import { bindNotesContext } from './runtime'

// Loaded when another module first asks for the picker, not with the entry chunk.
const NotePickAppend = lazyComponent(() => import('./NotePickAppend').then((m) => m.NotePickAppend))
// Mermaid loads with the first diagram another module shows.
const MermaidFigure = lazyComponent(() => import('./diagram/MermaidFigure').then((m) => m.MermaidFigure))

const SLOTS: { id: NotesSlotId; kind: 'action' | 'slash-command' | 'block' | 'selection-action'; title: string; description: string }[] = [
  { id: 'notes.toolbar.actions', kind: 'action', title: '笔记编辑器工具栏操作', description: '在当前打开笔记的顶部操作栏注入跨模块或自定义插件动作' },
  { id: 'notes.page.menu', kind: 'action', title: '笔记更多菜单', description: '当前打开笔记「更多」菜单里由其他模块提供的操作（生成知识卡片等）' },
  { id: 'notes.editor.slash', kind: 'slash-command', title: '笔记斜杠命令菜单', description: '在编辑器输入 / 时由其他模块提供的插入项（引用文章、AI 摘要等）' },
  { id: 'notes.content.block', kind: 'block', title: '笔记内嵌区块', description: '其他模块在笔记正文中渲染的引用块，模块关闭时原样保留' },
  { id: 'notes.editor.selection', kind: 'selection-action', title: '笔记选区动作', description: '选中正文后浮出的跨模块动作' },
]

type Caps = NotesFrontendCapabilities

/**
 * 笔记's frontend registration: declares the slots other modules contribute to and provides the
 * frontend capabilities they call instead of importing notes (docs/plans/service-registry-architecture.md §2.2).
 */
export function setupNotes(ctx: WorkbenchModuleContext): CleanupFn {
  bindNotesContext(ctx)
  const cleanups: CleanupFn[] = SLOTS.map((s) => ctx.slots.declareSlot(s))
  // 源码's architecture map (and other Mermaid figures) render with notes' diagram renderer.
  cleanups.push(
    ctx.slots.contributePanel<CodelabDiagramPayload>({
      id: 'notes.mermaid',
      contributorId: 'notes',
      target: 'codelab.diagram.renderers',
      title: 'Mermaid 图',
      render: ({ payload }) => <MermaidFigure code={payload.code} title={payload.title} />,
    }),
  )

  cleanups.push(
    ctx.capabilities.provide<Caps['notes.pick_and_append.v1']['req'], PickAndAppendRes>(
      'notes.pick_and_append.v1',
      (req) =>
        new Promise<PickAndAppendRes>((resolve) => {
          let result: PickAndAppendRes = null
          ctx.ui.openModal({
            title: req.title || '引用到笔记',
            description: req.description || '内容会加到所选笔记末尾，并附上出处。',
            onClose: () => resolve(result),
            render: ({ close }) => (
              <NotePickAppend
                markdown={String(req.markdown || '')}
                newTitle={String(req.new_title || '新笔记')}
                onDone={(n) => {
                  result = { saved: true, data: n }
                  close()
                }}
              />
            ),
          })
        }),
    ),
  )
  cleanups.push(
    ctx.capabilities.provide<Caps['notes.open.v1']['req'], Caps['notes.open.v1']['res']>('notes.open.v1', (req) => {
      const id = String(req?.id || '').trim()
      if (!id) return { ok: false }
      ctx.navigate({ module: 'notes', ref: id })
      return { ok: true }
    }),
  )
  return () => {
    cleanups.forEach((fn) => fn())
    bindNotesContext(null)
  }
}
