/*
 * 笔记's frontend contract: the capability IDs other modules call and the slots they contribute to,
 * with their payload types. Types only: other modules import it with `import type` and spell the IDs
 * as string literals (checked against the maps below), so they never load notes' code
 * (docs/plans/service-registry-architecture.md §0). `.v1` payloads only ever gain optional fields.
 */

/** Frontend capabilities notes provides (ctx.capabilities.call). */
export interface NotesFrontendCapabilities {
  /** Lets the user pick a note (recent, search, new, today's daily note) and appends Markdown to it. */
  'notes.pick_and_append.v1': { req: PickAndAppendReq; res: PickAndAppendRes }
  /** Opens a note in the notes page. */
  'notes.open.v1': { req: OpenNoteReq; res: { ok: boolean } }
}

/** Backend capabilities notes provides (same payloads as dashbord/modules/notes/contract). */
export interface NotesBackendCapabilities {
  'notes.create.v1': { req: CreateNoteReq; res: NoteRef & { content: string } }
  'notes.append.v1': { req: { note_id: string; markdown?: string; html?: string; source_url?: string }; res: NoteRef }
  'notes.append_daily.v1': { req: Record<string, string>; res: { date: string; exists: boolean; note_id?: string; title?: string; folder_title?: string } }
  'notes.search.v1': { req: { query?: string; parent_id?: string; tag?: string }; res: { notes: (NoteRef & { pinned: boolean; icon?: string; tags?: string[] })[] } }
}

export type NotesCapabilityId = keyof NotesFrontendCapabilities | keyof NotesBackendCapabilities

/** Slots notes owns. */
export type NotesSlotId = 'notes.toolbar.actions' | 'notes.page.menu' | 'notes.editor.slash' | 'notes.content.block' | 'notes.editor.selection'

/** `meta` notes passes to its slots' contributions (slash `when`, block renderers, actions). */
export interface NotesEditorMeta {
  noteId: string
  noteTitle: string
  locked: boolean
}

/**
 * `insertCtx.meta` of a notes.editor.slash command when it runs: the editor meta plus the selected
 * text and, on demand, the whole note as Markdown.
 */
export interface NotesSlashRunMeta extends NotesEditorMeta {
  selectionText: string
  getMarkdown: () => string
}

/** Payload of notes.editor.selection actions (the selection bubble and the right-click menu). */
export interface NotesSelectionPayload extends NotesEditorMeta {
  /** The selected text (plain, lines joined with \n). */
  text: string
}

/** Payload of notes.page.menu actions (the open note's more menu). */
export interface NotesPagePayload {
  noteId: string
  title: string
  locked: boolean
  /** The note's current Markdown. */
  getMarkdown: () => string
  /** The text selected in the page right now ('' when none). */
  getSelectionText: () => string
}

export interface NoteRef {
  id: string
  title: string
  parent_id?: string
  locked: boolean
  updated_at: string
}

export interface CreateNoteReq {
  id?: string
  parent_id?: string
  title: string
  markdown?: string
  html?: string
  source_url?: string
  overwrite?: boolean
  source?: string
  /** A new note's icon (an emoji); an overwrite keeps the existing one. */
  icon?: string
}

export interface PickAndAppendReq {
  /** The Markdown appended to (or starting) the chosen note. */
  markdown: string
  /** Title of the note created when the user picks "new note". */
  new_title: string
  /** Dialog title / description (defaults: 引用到笔记 / generic text). */
  title?: string
  description?: string
}

/** null when the user closed the dialog without choosing. */
export type PickAndAppendRes = { saved: true; data: { id: string; title: string } } | null

export interface OpenNoteReq {
  id: string
}
