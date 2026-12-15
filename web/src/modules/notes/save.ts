import type { ApiError } from '../../api'
import { notesApi, type Note, type NotePatch } from './api'

/*
 * Guarded saves: every write names the version it was made on, so text added elsewhere meanwhile
 * (扩展闪记, sync, another tab) is merged or kept in the history instead of being overwritten.
 */

/** The server version local edits are based on. */
export interface SaveBase {
  updated_at: string
  content: string
}

export type ConflictKind =
  /** The text did not change on the server (pin, icon, … did): save again on the new version. */
  | { kind: 'rebase' }
  /** Text was only added at the end. */
  | { kind: 'append'; tail: string }
  | { kind: 'diverged' }

/** Compares the server's text with the base our edits were made on. `sent` lists texts we wrote ourselves. */
export function classifyConflict(base: string, server: string, sent: (string | undefined)[]): ConflictKind {
  if (server === base || sent.includes(server)) return { kind: 'rebase' }
  const head = base.trimEnd()
  if (server.startsWith(head)) {
    const rest = server.slice(head.length)
    const tail = rest.trim()
    if (!tail) return { kind: 'rebase' }
    // A blank line separates appended blocks; without one the last paragraph itself was edited.
    if (!head || /^\s*\n\s*\n/.test(rest)) return { kind: 'append', tail }
  }
  return { kind: 'diverged' }
}

export function appendTail(content: string, tail: string): string {
  const head = content.trimEnd()
  return (head ? head + '\n\n' : '') + tail + '\n'
}

export const isConflictError = (e: unknown) => (e as ApiError)?.status === 409 && (e as ApiError)?.code === 'note_conflict'

/** Writes still in flight per note: a page opened again waits for them before loading. */
const inFlight = new Map<string, Promise<unknown>>()

export function trackWrite<T>(id: string, p: Promise<T>): Promise<T> {
  inFlight.set(id, p)
  const done = () => {
    if (inFlight.get(id) === p) inFlight.delete(id)
  }
  p.then(done, done)
  return p
}

export const writesSettled = (id: string): Promise<unknown> => (inFlight.get(id) || Promise.resolve()).catch(() => {})

export type SaveResult = { kind: 'saved'; note: Note } | { kind: 'append'; tail: string; server: Note } | { kind: 'diverged'; server: Note }

/** Saves patch on top of base; reports what happened when the text changed on the server. */
export async function saveNote(id: string, patch: NotePatch, base: SaveBase | undefined, sent: (string | undefined)[]): Promise<SaveResult> {
  let at = base?.updated_at
  for (let attempt = 0; ; attempt++) {
    try {
      return { kind: 'saved', note: await notesApi.update(id, at ? { ...patch, base_updated_at: at } : patch) }
    } catch (e) {
      if (!isConflictError(e) || !base || attempt >= 4) throw e
      const server = await notesApi.get(id)
      if (patch.content !== undefined) {
        if (server.locked && !server.unlocked) throw Object.assign(new Error('笔记已锁定，请输入密码解锁'), { status: 423 })
        const c = classifyConflict(base.content, server.content, [...sent, patch.content])
        if (c.kind !== 'rebase') return { ...c, server }
      }
      at = server.updated_at
    }
  }
}

/** For pages being left, where nobody can be asked: merges appended text, otherwise keeps the replaced version in the history. */
export async function saveNoteAndLeave(id: string, patch: NotePatch, base: SaveBase | undefined, sent: (string | undefined)[]): Promise<Note> {
  const r = await saveNote(id, patch, base, sent)
  if (r.kind === 'saved') return r.note
  if (r.kind === 'append' && patch.content !== undefined) {
    const merged = { ...patch, content: appendTail(patch.content, r.tail) }
    return notesApi.update(id, { ...merged, base_updated_at: r.server.updated_at, on_conflict: 'snapshot' })
  }
  return notesApi.update(id, { ...patch, base_updated_at: base?.updated_at, on_conflict: 'snapshot' })
}

