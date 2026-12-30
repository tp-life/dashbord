/** 版本预览只接受同仓库、相同提交和所有选项均未变化的完整计划。 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { nextPrerelease, resumeProblem, releaseGoal, validReleaseVersion } from '../src/releaseIntent.ts'

/** 无参数、无返回值。缺失目标、同名版本被替换或平台无法保留选项仍可续办时断言失败。 */
test('续办需匹配完整计划，不能静默退回默认版本或正式发布', () => {
  const plan = { version: 'v1.0.0-beta.1', target: 'a'.repeat(64), sha: 'b'.repeat(40), notes: '说明',
    push: true, create_release: true, draft: true, prerelease: true }
  const current = { target: plan.target, history: [{ ...plan }], provider: 'github' }
  assert.equal(resumeProblem(plan, current), '')
  assert.equal(releaseGoal(plan), '预发布草稿')
  for (const changed of [{ target: '' }, { target: 'c'.repeat(64) }, { provider: 'gitlab' }, { history: [] }]) {
    assert.ok(resumeProblem(plan, { ...current, ...changed }))
  }
  for (const changed of [{ sha: 'd'.repeat(40) }, { notes: '已改' }, { draft: false }, { prerelease: false }]) {
    assert.ok(resumeProblem({ ...plan, ...changed }, current))
  }
})

/** 无参数、无返回值。错误接受预发布前导零、丢失构建信息或长编号舍入时断言失败。 */
test('版本草稿区分预发布编号与构建元数据', () => {
  assert.equal(nextPrerelease('v2.1.0+build-01'), 'v2.1.0-rc.1+build-01')
  assert.equal(nextPrerelease('2.1.0-beta'), '2.1.0-beta.1')
  assert.equal(nextPrerelease('v1.0.0-alpha.99999999999999999'), 'v1.0.0-alpha.100000000000000000')
  assert.equal(validReleaseVersion('1.0.0-beta.0+001'), true)
  for (const value of ['1.0.0-beta.01', '1.0.0-rc.lock', '01.0.0', 'v1.0.0-' + 'x'.repeat(240)]) {
    assert.equal(validReleaseVersion(value), false)
    assert.equal(nextPrerelease(value), '')
  }
})
