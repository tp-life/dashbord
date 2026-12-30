/** 本地构造版本化创建消息与回执，避免测试依赖笔记模块类型或读取真实正文。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { confirmedNote } from '../src/noteReceipt.ts'

/** 无参数、无返回值。核对只返回导航标识，旧提供者、错配和状态变化必须拒绝。 */
test('笔记创建只接受同一意图的明确回执', () => {
  const req = { id: 'a', parent_id: 'p', title: '  周报 ', markdown: '\n正文\n\n' }
  const receipt = { id: 'a', parent_id: 'p', title: '周报', content: '正文\n', icon: '', locked: false, verified_create: true }
  assert.deepEqual(confirmedNote(req, receipt), { id: 'a' })
  for (const patch of [
    { id: 'b' }, { parent_id: 'q' }, { title: '月报' }, { content: '另一份\n' }, { icon: '📘' },
    { locked: true }, { deleted_at: '2026-12-30T00:00:00Z' }, { verified_create: undefined },
  ]) {
    assert.throws(() => confirmedNote(req, { ...receipt, ...patch }), /未通过核对/)
  }
  // 无上级的主笔记允许空目录。与笔记端保持一致，开头的字节序标记并非可丢弃空白。
  assert.deepEqual(confirmedNote({ ...req, parent_id: undefined, markdown: '\u0085\ufeff正文\n' },
    { ...receipt, parent_id: '', content: '\ufeff正文\n' }), { id: 'a' })
})
