/** 多仓库确认范围与重试回归。全部使用内存快照，不发出写请求。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { repoPlanMatches, repoReceiptMatches, repoReportRows, repoReady, repoVisible, retryRepos } from '../src/repoBatchState.ts'

const source = { id: 'a', name: '仓库甲', updated_at: 'v1', local_dir: '/repo' }
const plan = { id: 'a', action: 'test', updated_at: 'v1', group: 'shared', root: '/repo', command: 'make test', target: 'make:test', ticket: 'once' }
const row = { source, selected: true, plan }

/** 无输入或返回值。缺失证据、已有结果和路径漂移被接受时断言失败。 */
test('确认绑定项目、目录和完整批准', () => {
  assert.ok(repoReady(row))
  for (const change of [{ action: '' }, { updated_at: 'v0' }, { ticket: '' }, { id: 'b' }, { group: '' }, { command: '' }, { root: '' }, { reason: '阻断' }]) {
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
  const failed = { ...row, result: { id: 'a', ticket: 'once', outcome: 'failed' } }
  const rows = [failed, ...['skipped', 'success', 'running', 'unconfirmed'].map(outcome => ({
    ...row, source: { ...source, id: outcome }, plan: { ...plan, id: outcome, group: outcome, ticket: outcome },
    result: { id: outcome, ticket: outcome, outcome },
  }))]
  const visible = rows.map(item => item.source)
  assert.deepEqual(retryRepos(rows, visible), [{ source, selected: false, wanted: 'make:test' }])
  assert.deepEqual(retryRepos(rows, []), [])
  assert.deepEqual(retryRepos(rows, [{ ...source, updated_at: 'v2' }]), [])
  rows.at(-1).plan.group = plan.group
  assert.deepEqual(retryRepos(rows, visible), [])
  for (const change of [{ id: 'other' }, { ticket: 'other' }, { ticket: undefined }, { outcome: 'invalid' }]) {
    const result = { ...failed.result, ...change }
    assert.equal(repoReceiptMatches(plan, result), false)
    assert.deepEqual(retryRepos([{ ...failed, result }], visible), [])
  }
})

/** 无参数和返回值。其他操作、改选的目标或旧版响应不能授权派发，重试只替换再次确认的行。 */
test('重新预览只覆盖本次确认的失败项', () => {
  assert.equal(repoPlanMatches('build', row, plan), false)
  assert.equal(repoPlanMatches('test', { ...row, wanted: 'make:test:all' }, plan), false)
  const other = { ...row, source: { ...source, id: 'b' }, plan: { ...plan, id: 'b', ticket: 'second' } }
  const next = { ...row, plan: { ...plan, ticket: 'fresh' } }
  const report = repoReportRows([row, other], [row])
  assert.equal(report[1].plan.ticket, undefined)
  assert.equal(other.plan.ticket, 'second')
  for (const outcome of ['failed', 'success', 'unconfirmed', 'skipped']) {
    const previous = { ...row, result: { id: 'a', ticket: 'once', outcome } }
    const untouched = { ...other, result: { id: 'b', ticket: 'second', outcome: 'failed' } }
    assert.deepEqual(repoReportRows([previous, untouched], [next]), [outcome === 'failed' ? next : previous, untouched])
  }
})
