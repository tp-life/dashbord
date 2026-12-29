import { getProjectsContext } from './setup'

/*
 * Projects' link to 笔记: the project's doc note is created, searched and appended to through
 * notes' backend capabilities (notes.create.v1 / search.v1 / append.v1), without importing
 * @workbench-modules/notes/contract.
 */

export interface NoteHit {
  id: string
  title: string
  icon?: string
  parent_id?: string
  locked: boolean
  pinned: boolean
  tags?: string[]
  updated_at: string
}

interface NoteCreateReq {
  id?: string
  parent_id?: string
  title: string
  icon?: string
  markdown?: string
  source?: string
  overwrite?: boolean
}

interface NoteCreateRes {
  id: string
  title: string
  parent_id?: string
}

interface NoteAppendRes {
  id: string
  title: string
  parent_id?: string
  locked: boolean
  updated_at: string
}

interface NotesCaps {
  'notes.create.v1': { req: NoteCreateReq; res: NoteCreateRes }
  'notes.append.v1': { req: { note_id: string; markdown: string }; res: NoteAppendRes }
  'notes.search.v1': { req: { query?: string; parent_id?: string; tag?: string }; res: { notes: NoteHit[] } }
}

function call<K extends keyof NotesCaps>(id: K, req: NotesCaps[K]['req']): Promise<NotesCaps[K]['res']> {
  const ctx = getProjectsContext()
  if (!ctx) return Promise.reject(new Error('笔记未开启'))
  return ctx.capabilities.call<NotesCaps[K]['req'], NotesCaps[K]['res']>(id, req)
}

export const notesLink = {
  create: (req: NoteCreateReq) => call('notes.create.v1', { ...req, source: req.source || '项目' }),
  append: (noteId: string, markdown: string) => call('notes.append.v1', { note_id: noteId, markdown }),
  search: (query: string) => call('notes.search.v1', { query }).then((r) => r.notes || []),
}
