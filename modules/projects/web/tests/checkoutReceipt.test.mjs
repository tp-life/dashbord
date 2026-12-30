/** 使用内存中的评审和本机状态验证检出确认，不访问实际平台或目录。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { verifyCheckoutPreview, verifyCheckoutReceipt } from '../src/checkoutReceipt.ts'

const target = { source_key: 'source', head_sha: 'a'.repeat(40), new_branch: 'review/12' }
const view = { ...target, project_id: 'one', number: 12, from_branch: 'main', from_head: 'b'.repeat(40), token: 'c'.repeat(64) }

/** 无参数或返回值。来源、项目、编号、目标分支及完整提交必须与选择一致，缺少有效批准时断言失败。 */
test('评审检出预览绑定来源、目标与本机起点', () => {
  verifyCheckoutPreview('one', 12, target, view)
  for (const mismatch of [
    { project_id: 'two' }, { number: 13 }, { source_key: 'other' }, { new_branch: 'old' },
    { head_sha: view.from_head }, { from_branch: undefined }, { from_head: 'short' }, { token: '' },
  ]) {
    assert.throws(() => verifyCheckoutPreview('one', 12, target, { ...view, ...mismatch }), /预览/)
  }
})

/** 无参数或返回值。检出后游离、钩子换分支或不同窗口回执被接受时，断言失败。 */
test('检出只有在新分支和目标提交都核对后才显示成功', () => {
  const status = { head_sha: target.head_sha, branch: target.new_branch }
  const result = { ok: true, project: { id: 'one' }, token: view.token, branch: target.new_branch, status }
  verifyCheckoutReceipt(view, result)
  for (const mismatch of [
    { ok: false }, { project: { id: 'two' } }, { token: 'e'.repeat(64) }, { branch: 'old' },
    { status: { ...status, detached: true } }, { status: { ...status, branch: 'main' } },
    { status: { ...status, head_sha: view.from_head } }, { status: undefined },
  ]) {
    assert.throws(() => verifyCheckoutReceipt(view, { ...result, ...mismatch }), /未确认/)
  }
})
