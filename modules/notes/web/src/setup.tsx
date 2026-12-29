import type { CleanupFn, WorkbenchModuleContext } from '@workbench/sdk'
import { lazyComponent } from '@workbench/ui'
import type { NotesFrontendCapabilities, PickAndAppendRes } from './contract'

/** 消费侧最小插槽载荷，避免跨模块导入 codelab/contract。 */
interface CodelabDiagramPayload {
  code: string
  title?: string
}
import { notesManifest } from './manifest'
import { bindNotesContext } from './runtime'

// Loaded when another module first asks for the picker, not with the entry chunk.
const NotePickAppend = lazyComponent(() => import('./NotePickAppend').then((m) => m.NotePickAppend))
// Mermaid loads with the first diagram another module shows.
const MermaidFigure = lazyComponent(() => import('./diagram/MermaidFigure').then((m) => m.MermaidFigure))

type Caps = NotesFrontendCapabilities

/**
 * 笔记's frontend registration: declares the slots other modules contribute to and provides the
 * frontend capabilities they call instead of importing notes (docs/plans/service-registry-architecture.md §2.2).
 */
export function setupNotes(ctx: WorkbenchModuleContext): CleanupFn {
  bindNotesContext(ctx)
  const cleanups: CleanupFn[] = (notesManifest.slots || []).map((s) => ctx.slots.declareSlot(s))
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
