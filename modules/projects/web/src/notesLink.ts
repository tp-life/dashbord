/** 项目侧自有的笔记消息定义，仅通过宿主授权的公开能力交互。 */
import { confirmedNote, type NoteCreation, type NoteReceipt } from './noteReceipt'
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

interface NoteAppendRes {
  id: string
  title: string
  parent_id?: string
  locked: boolean
  updated_at: string
}

interface NotesCaps {
  'notes.create.v1': { req: NoteCreation & { source: string; verify_create: true }; res: NoteReceipt }
  'notes.append.v1': { req: { note_id: string; conditional: { expected_updated_at: string; markdown: string } }; res: NoteAppendRes }
  'notes.search.v1': { req: { query: string; linkable_only: true }; res: { notes: NoteHit[]; linkable_only?: boolean } }
}

/** 传入能力标识 id（K）和对应请求 req，返回响应 Promise。宿主缺席或拒绝时向调用方传递错误。 */
function call<K extends keyof NotesCaps>(id: K, req: NotesCaps[K]['req']): Promise<NotesCaps[K]['res']> {
  const ctx = getProjectsContext()
  if (!ctx) return Promise.reject(new Error('笔记未开启'))
  return ctx.capabilities.call<NotesCaps[K]['req'], NotesCaps[K]['res']>(id, req)
}

export const notesLink = {
  /** 接收 req（带稳定标识的创建参数），返回核对后的页面标识。回执缺失时不自动重发或改为覆盖。 */
  create: async (req: NoteCreation) => {
    const result = await call('notes.create.v1', { ...req, source: '项目', verify_create: true })
    return confirmedNote(req, result)
  },
  /** 接收 noteId、version、markdown（目标、预期版本和正文字符串），返回追加结果。旧提供者无法解析条件正文时拒绝写入。 */
  append: async (noteId: string, version: string, markdown: string) => {
    if (!noteId || !version || !markdown.trim()) throw new Error('缺少追加目标、版本或正文')
    const result = await call('notes.append.v1', { note_id: noteId, conditional: { expected_updated_at: version, markdown } })
    if (result.id !== noteId || result.locked !== false || !result.updated_at || result.updated_at === version) {
      throw new Error('追加结果未确认')
    }
    return result
  },
  /** 按 query（字符串）取可关联目录，返回候选列表。旧提供者未确认权限过滤时拒绝展示结果。 */
  search: async (query: string): Promise<NoteHit[]> => {
    const result = await call('notes.search.v1', { query, linkable_only: true })
    if (result.linkable_only !== true) throw new Error('笔记模块尚不支持关联筛选')
    return result.notes || []
  },
}
