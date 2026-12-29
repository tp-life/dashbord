/** 项目侧自有的笔记消息定义，仅通过宿主授权的公开能力交互。 */
import { getProjectsContext } from './setup'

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
  'notes.search.v1': { req: { query: string; linkable_only: true }; res: { notes: NoteHit[]; linkable_only?: boolean } }
}

/** 传入能力标识 id（K）和对应请求 req，返回响应 Promise。宿主缺席或拒绝时向调用方传递错误。 */
function call<K extends keyof NotesCaps>(id: K, req: NotesCaps[K]['req']): Promise<NotesCaps[K]['res']> {
  const ctx = getProjectsContext()
  if (!ctx) return Promise.reject(new Error('笔记未开启'))
  return ctx.capabilities.call<NotesCaps[K]['req'], NotesCaps[K]['res']>(id, req)
}

export const notesLink = {
  /** 按 req（NoteCreateReq）在线新建，返回笔记回执，失败或超时时不自动重复写入。 */
  create: (req: NoteCreateReq) => call('notes.create.v1', { ...req, source: req.source || '项目' }),
  /** 按 noteId 和 markdown（字符串）在线追加，返回回执，失败由调用方处理。 */
  append: (noteId: string, markdown: string) => call('notes.append.v1', { note_id: noteId, markdown }),
  /** 按 query（字符串）取可关联目录，返回候选列表。旧提供者未确认权限过滤时拒绝展示结果。 */
  search: async (query: string): Promise<NoteHit[]> => {
    const result = await call('notes.search.v1', { query, linkable_only: true })
    if (result.linkable_only !== true) throw new Error('笔记模块尚不支持关联筛选')
    return result.notes || []
  },
}
