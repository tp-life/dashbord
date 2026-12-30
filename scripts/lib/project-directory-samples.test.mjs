/** 只覆盖目录样本和统计口径，不启动浏览器或宿主。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { distribution, fixture, size, summarize } from './project-directory-samples.mjs'

/** 无参数、无返回值。重复身份、样本越界、目标被回收或样本分布变化时断言失败。 */
test('千项目样本分布和查询目标固定', () => {
  const rows = Array.from({ length: size }, (_, i) => fixture(i))
  assert.equal(new Set(rows.map(row => row.create.operation_id)).size, 1000)
  assert.equal(rows.filter(row => row.meta.archived).length, 50)
  assert.equal(rows.filter(row => row.recycle).length, 50)
  assert.equal(rows.filter(row => !!row.meta.repo_remote).length, 200)
  assert.equal(rows.filter(row => !row.recycle && !row.meta.archived && row.create.name.endsWith('q69-0999')).length, 1)
  assert.throws(() => fixture(size), RangeError)
})

/** 无参数、无返回值。最近秩取值、样本量或失败计数错误时断言失败。 */
test('不插值、不忽略超时、不把样本不足判成达标', () => {
  const measurements = Array.from({ length: 101 }, (_, i) => ({ ms: 101 - i }))
  const good = distribution(measurements, 96)
  assert.equal(good.p50, 51)
  assert.equal(good.p95, 96)
  assert.equal(good.max, 101)
  assert.equal(good.verdict, 'passed')
  assert.equal(distribution(measurements, 95).verdict, 'over-budget')
  assert.equal(distribution(measurements.slice(2), 150).verdict, 'insufficient')
  assert.equal(distribution([], 1000).p95, null)
  const bad = distribution([...measurements, { failure: 'timeout' }, {}, { ms: NaN }, { ms: -1 }], 150)
  assert.equal(bad.valid, 101)
  assert.equal(bad.timeouts, 1)
  assert.equal(bad.errors, 3)
  assert.equal(bad.verdict, 'failed')
})

/** 无参数、无返回值。预热污染热缓存、缺失交互或缺少页面读取证据仍报告达标时断言失败。 */
test('首屏、检索、筛选、回车和分页证据共同决定验收结果', () => {
  const fast = { ms: 30 }
  const row = {
    phase: 'warm', ready: fast, directory: fast, first: fast, repeat: fast, empty: fast, filter: fast,
    keyboard: { opened: true }, pages: [{ read: 3, wait: 8, receive: 1, bytes: 512, status: 200 }],
  }
  const rounds = [{ ...row, phase: 'cold' }, { ...row, phase: 'preheat', ready: { ms: 2000 } },
    ...Array.from({ length: 100 }, () => ({ ...row }))]
  const report = summarize(rounds)
  assert.equal(report.metrics.warm.max, 30)
  assert.equal(report.metrics.warm.attempts, 100)
  assert.equal(report.metrics.read.p95, 3)
  assert.ok(report.passed)
  // 计划 101 轮却在最后一次关窗时断开，即便已达到最低样本数也不能放行。
  assert.equal(summarize(rounds, 101).passed, false)
  assert.equal(summarize([...rounds, { phase: 'warm', ready: { failure: 'close' } }], 101).passed, false)
  for (const changed of [{ keyboard: {} }, { pages: [] }, { browserErrors: 1 }, { filter: undefined },
    { ready: { failure: 'timeout' } }, { pages: [{ ...row.pages[0], read: null }] }]) {
    assert.equal(summarize([...rounds.slice(0, -1), { ...row, ...changed }]).passed, false)
  }
})
