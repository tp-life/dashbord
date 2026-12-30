/** 项目窗口只根据当前回执展示目录和标题。所有示例均为本地协议样本，不依赖实际笔记数据。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { matchesKnowledgePage, matchesNoteTree } from '../src/knowledgePage.ts'

const windowInfo = { project_id: 'p', scope: 'a'.repeat(64) }
const updated_at = '2026-12-30T00:00:00Z'
const root = { id: 'main', title: '目录', depth: 0, updated_at }
const child = { ...root, id: 'child', parent_id: root.id, depth: 1 }

/** 无参数或返回值。跨项目、孤立子页、重复标识或拒绝访问后仍附带标题时，必须拒绝整棵目录。 */
test('主树只接受当前项目下层级连续的授权目录', () => {
  const tree = { ...windowInfo, root, status: 'linked', note_id: root.id, children: [child] }
  assert.equal(matchesNoteTree(tree, 'p', root.id), true)
  assert.equal(matchesNoteTree(tree, 'q', root.id), false)
  assert.equal(matchesNoteTree(tree, 'p', 'another'), false)
  for (const invalid of [
    { scope: '' }, { children: [child, child] }, { children: [{ ...child, depth: 2 }] },
    { status: 'denied' }, { children: [{ ...child, parent_id: 'other' }] },
  ]) assert.equal(matchesNoteTree({ ...tree, ...invalid }, 'p', root.id), false)
  const unavailable = { ...tree, status: 'unavailable', root: null, children: [] }
  assert.equal(matchesNoteTree(unavailable, 'p', root.id), true)
  assert.equal(matchesNoteTree({ ...unavailable, status: 'unlinked', note_id: '' }, 'p', ''), true)
})

/** 无参数或返回值。无权标题允许缺省，错位标题、回退游标和页面重叠导致断言失败。 */
test('共享页逐条匹配标识并按服务端字符顺序前进', () => {
  const items = [{ id: 'main', header: root }, { id: '\uE000' }, { id: '😀' }]
  const page = { ...windowInfo, items, updated_at, next: '', headers_unavailable: false }
  assert.equal(matchesKnowledgePage(page, 'p', 'a'), true)
  assert.equal(matchesKnowledgePage(page, 'p', 'main'), false)
  assert.equal(matchesKnowledgePage(page, 'q', ''), false)
  for (const invalid of [
    { items: [{ id: 'other', header: root }] }, { items: [items[0], items[0]] },
    { next: 'main' }, { headers_unavailable: true }, { updated_at: 'invalid' },
  ]) assert.equal(matchesKnowledgePage({ ...page, ...invalid }, 'p', ''), false)
  const full = Array.from({ length: 25 }, (_, i) => ({ id: String(100 + i) }))
  assert.equal(matchesKnowledgePage({ ...page, items: full, next: '124' }, 'p', ''), true)
  assert.equal(matchesKnowledgePage({ ...page, items: full, next: '123' }, 'p', ''), false)
})
