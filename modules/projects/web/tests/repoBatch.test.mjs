/** 多仓库确认范围与重试回归。全部使用内存快照，不发出写请求。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { repoReady, repoVisible, retryRepos } from '../src/repoBatchState.ts'

const source = { id: 'a', name: '仓库甲', updated_at: 'v1', local_dir: '/repo' }
const plan = { id: 'a', group: 'shared', root: '/repo', command: 'make test', target: 'make:test', ticket: 'once' }
const row = { source, selected: true, plan }

/** 无输入或返回值。缺失证据、已有结果和路径漂移被接受时断言失败。 */
test('确认绑定项目、目录和完整批准', () => {
  assert.ok(repoReady(row))
  for (const change of [{ ticket: '' }, { id: 'b' }, { group: '' }, { command: '' }, { root: '' }, { reason: '阻断' }]) {
    assert.equal(repoReady({ ...row, plan: { ...plan, ...change } }), false)
  }
  assert.equal(repoReady({ ...row, result: { id: 'a', outcome: 'failed' } }), false)
  assert.ok(repoVisible(source, [source]))
  for (const change of [{ id: 'b' }, { updated_at: 'v2' }, { local_dir: '/elsewhere' }]) {
    assert.equal(repoVisible(source, [{ ...source, ...change }]), false)
  }
})

/** 无输入或返回值。失败重试应丢弃旧授权，跳过、未知、错位与运行中结果均不可重放。 */
test('只为仍在范围内的明确失败项请求新预览', () => {
  const rows = ['failed', 'skipped', 'success', 'running', 'unconfirmed'].map(outcome => ({ ...row, result: { id: 'a', outcome } }))
  rows.push({ ...row, result: { id: 'other', outcome: 'failed' } })
  assert.deepEqual(retryRepos(rows, [source]), [{ source, selected: false, wanted: 'make:test' }])
  assert.deepEqual(retryRepos(rows, []), [])
  assert.deepEqual(retryRepos(rows, [{ ...source, updated_at: 'v2' }]), [])
})
