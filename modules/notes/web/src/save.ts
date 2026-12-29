import type { ApiError } from './runtime'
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

export interface MergeHunk {
  index: number
  kind: 'same' | 'conflict'
  /** 已自动合入的文本（kind === 'same' 时有效）。 */
  text?: string
  base?: string
  local?: string
  remote?: string
}

export interface ThreeWayMergeResult {
  clean: boolean
  merged: string
  hunks: MergeHunk[]
}

/** 将 Markdown 按空行切分为段落块，保留段落内部换行。 */
function splitParagraphs(text: string): string[] {
  const norm = text.replace(/\r\n/g, '\n').trim()
  if (!norm) return []
  return norm.split(/\n{2,}/)
}

/**
 * 基于共同基线的段落级三方合并：
 * - 双方未修改同一段落时自动无损合并（clean=true）；
 * - 同一段落同时被两端改为不同内容时返回结构化冲突块，供用户逐段选择本机、远端或两者。
 */
export function threeWayMergeParagraphs(base: string, local: string, remote: string): ThreeWayMergeResult {
  if (local === remote) {
    return { clean: true, merged: local, hunks: local ? [{ index: 0, kind: 'same', text: local }] : [] }
  }
  if (local === base) {
    return { clean: true, merged: remote, hunks: remote ? [{ index: 0, kind: 'same', text: remote }] : [] }
  }
  if (remote === base) {
    return { clean: true, merged: local, hunks: local ? [{ index: 0, kind: 'same', text: local }] : [] }
  }

  const b = splitParagraphs(base)
  const l = splitParagraphs(local)
  const r = splitParagraphs(remote)
  const maxLen = Math.max(b.length, l.length, r.length)
  const hunks: MergeHunk[] = []
  let clean = true

  for (let i = 0; i < maxLen; i++) {
    const bp = b[i] ?? ''
    const lp = l[i] ?? ''
    const rp = r[i] ?? ''
    if (lp === rp) {
      if (lp) hunks.push({ index: i, kind: 'same', text: lp })
    } else if (lp === bp) {
      if (rp) hunks.push({ index: i, kind: 'same', text: rp })
    } else if (rp === bp) {
      if (lp) hunks.push({ index: i, kind: 'same', text: lp })
    } else {
      clean = false
      hunks.push({ index: i, kind: 'conflict', base: bp, local: lp, remote: rp })
    }
  }

  const merged = clean
    ? hunks
        .map((h) => h.text || '')
        .filter(Boolean)
        .join('\n\n') + (hunks.length ? '\n' : '')
    : ''
  return { clean, merged, hunks }
}

/** 根据用户对每个冲突段落的选择（local / remote / both）组装最终合并正文。 */
export function applyHunkChoices(hunks: MergeHunk[], choices: Record<number, 'local' | 'remote' | 'both'>): string {
  const parts: string[] = []
  for (const h of hunks) {
    if (h.kind === 'same') {
      if (h.text) parts.push(h.text)
      continue
    }
    const pick = choices[h.index] || 'local'
    if (pick === 'local') {
      if (h.local) parts.push(h.local)
    } else if (pick === 'remote') {
      if (h.remote) parts.push(h.remote)
    } else {
      if (h.local) parts.push(h.local)
      if (h.remote && h.remote !== h.local) parts.push(h.remote)
    }
  }
  return parts.join('\n\n') + (parts.length ? '\n' : '')
}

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

export type SaveResult =
  | { kind: 'saved'; note: Note }
  | { kind: 'append'; tail: string; server: Note }
  | { kind: 'merged'; content: string; server: Note }
  | { kind: 'diverged'; server: Note; hunks: MergeHunk[] }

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
        if (c.kind === 'append') return { ...c, server }
        if (c.kind === 'diverged') {
          const m = threeWayMergeParagraphs(base.content, patch.content, server.content)
          if (m.clean) {
            return { kind: 'merged', content: m.merged, server }
          }
          return { kind: 'diverged', server, hunks: m.hunks }
        }
      }
      at = server.updated_at
    }
  }
}

/** For pages being left, where nobody can be asked: merges non-overlapping edits or appended text, otherwise keeps the replaced version in the history. */
export async function saveNoteAndLeave(id: string, patch: NotePatch, base: SaveBase | undefined, sent: (string | undefined)[]): Promise<Note> {
  const r = await saveNote(id, patch, base, sent)
  if (r.kind === 'saved') return r.note
  if (r.kind === 'append' && patch.content !== undefined) {
    const merged = { ...patch, content: appendTail(patch.content, r.tail) }
    return notesApi.update(id, { ...merged, base_updated_at: r.server.updated_at, on_conflict: 'snapshot' })
  }
  if (r.kind === 'merged') {
    const merged = { ...patch, content: r.content }
    return notesApi.update(id, { ...merged, base_updated_at: r.server.updated_at, on_conflict: 'snapshot' })
  }
  return notesApi.update(id, { ...patch, base_updated_at: base?.updated_at, on_conflict: 'snapshot' })
}
