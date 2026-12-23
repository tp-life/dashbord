import type { NotesBackendCapabilities as Caps } from '@workbench-modules/notes/contract'
import { getProjectsContext } from './setup'

/*
 * Projects' link to 笔记 (Phase 3C): the project's doc note is created, searched and appended to
 * through notes' backend capabilities (notes.create.v1 / search.v1 / append.v1), never notes' code.
 */

function call<K extends keyof Caps>(id: K, req: Caps[K]['req']): Promise<Caps[K]['res']> {
  const ctx = getProjectsContext()
  if (!ctx) return Promise.reject(new Error('笔记未开启'))
  return ctx.capabilities.call<Caps[K]['req'], Caps[K]['res']>(id, req)
}

export const notesLink = {
  create: (req: Caps['notes.create.v1']['req']) => call('notes.create.v1', { ...req, source: req.source || '项目' }),
  append: (noteId: string, markdown: string) => call('notes.append.v1', { note_id: noteId, markdown }),
  search: (query: string) => call('notes.search.v1', { query }).then((r) => r.notes || []),
}

export type NoteHit = Awaited<ReturnType<typeof notesLink.search>>[number]
