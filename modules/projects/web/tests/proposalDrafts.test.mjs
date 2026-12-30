/** 本机建单草稿使用进程内存储替身，验证原文隔离与显式删除，不读取用户浏览器数据。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { draftAccess } from '../src/taskDraftVault.ts'
import { loadProposalDrafts, removeProposalDraft, saveProposalDraft } from '../src/proposalDrafts.ts'

/** 无参构造可枚举密文键的存储对象，返回独立存储，无异常。 */
function memory() {
  return Object.create({
    /** 按 name（存储键）读出字符串，缺失返回 null，无异常。 */
    getItem(name) { return this[name] ?? null },
    /** 接收 name（存储键）和 value（密文）写入内存，无返回值或错误。 */
    setItem(name, value) { this[name] = value },
    /** 按 name（存储键）移除内存记录，无返回值或错误。 */
    removeItem(name) { delete this[name] },
  })
}

/** 无参数，返回异步断言。跨来源读取、误存审批数据、损坏记录被清理或并行窗口互相覆盖均失败。 */
test('建单草稿隔离来源和身份，只恢复表单原文，损坏和并发版本保留', async () => {
  const storage = memory()
  const access = await draftAccess({ scope: 'a'.repeat(64), key: btoa('s'.repeat(32)) })
  const fields = { title: '原稿', source_branch: 'dev/ui', target_branch: 'main', draft: true, body: '合并说明'.repeat(4000) }
  const one = await saveProposalDraft(access, 'repo1', { ...fields, ticket: '不能持久化' }, storage)
  const two = await saveProposalDraft(access, 'repo1', { ...fields, title: '另一窗口' }, storage)
  assert.notEqual(one.name, two.name)
  assert.deepEqual(one.text, fields)
  assert.equal((await loadProposalDrafts(access, 'repo2', storage)).entries.length, 0)
  assert.equal((await loadProposalDrafts({ ...access, scope: 'b'.repeat(64) }, 'repo1', storage)).entries.length, 0)
  const result = await loadProposalDrafts(access, 'repo1', storage)
  assert.equal(result.entries.length, 2)
  assert.deepEqual(result.entries.find(entry => entry.name === one.name).text, fields)
  storage.setItem(one.name, two.sealed)
  removeProposalDraft(one, storage)
  assert.equal((await loadProposalDrafts(access, 'repo1', storage)).unreadable, 1)
  removeProposalDraft(two, storage)
  assert.deepEqual(Object.keys(storage), [one.name])
})
