import { api } from '../../../api'
import { unlockHeaders } from '../api'
import type { AiDiagramGenerateInput, AiDiagramGenerateResult, DiagramUpsertInput, NoteDiagramDTO } from './types'

function withUnlock(noteId?: string): Record<string, string> | undefined {
  if (!noteId) return undefined
  const h = unlockHeaders(noteId)
  return Object.keys(h).length ? h : undefined
}

export const diagramApi = {
  create: (input: DiagramUpsertInput) =>
    api<NoteDiagramDTO>('/api/notes/diagrams', {
      method: 'POST',
      headers: withUnlock(input.note_id),
      body: JSON.stringify(input),
    }),

  get: (id: string, noteId?: string) => {
    const qs = noteId ? `?note_id=${encodeURIComponent(noteId)}` : ''
    return api<NoteDiagramDTO>(`/api/notes/diagrams/${encodeURIComponent(id)}${qs}`, {
      headers: withUnlock(noteId),
    })
  },

  preview: (id: string, noteId?: string) => {
    const qs = noteId ? `?note_id=${encodeURIComponent(noteId)}` : ''
    return api<NoteDiagramDTO>(`/api/notes/diagrams/${encodeURIComponent(id)}/preview${qs}`, {
      headers: withUnlock(noteId),
    })
  },

  update: (id: string, input: DiagramUpsertInput) =>
    api<NoteDiagramDTO>(`/api/notes/diagrams/${encodeURIComponent(id)}`, {
      method: 'PUT',
      headers: withUnlock(input.note_id),
      body: JSON.stringify(input),
    }),

  remove: (id: string, noteId?: string) => {
    const qs = noteId ? `?note_id=${encodeURIComponent(noteId)}` : ''
    return api<{ ok: boolean }>(`/api/notes/diagrams/${encodeURIComponent(id)}${qs}`, {
      method: 'DELETE',
      headers: withUnlock(noteId),
    })
  },

  aiGenerate: (input: AiDiagramGenerateInput) =>
    api<AiDiagramGenerateResult>('/api/notes/diagrams/ai-generate', {
      method: 'POST',
      headers: withUnlock(input.note_id),
      body: JSON.stringify(input),
    }),
}
