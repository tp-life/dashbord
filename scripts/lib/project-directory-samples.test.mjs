/** 只覆盖目录样本和统计口径，不启动浏览器或宿主。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { distribution, fixture, size, summarize } from './project-directory-samples.mjs'
import { alignDirectoryFeatures, compareDirectory, sharedProject } from './project-directory-comparison.mjs'

/** 无参数，返回测试完成信号。核对默认模块差异被消除，设置写入被忽略或缺少共同模块时拒绝采样。 */
test('同一扩展组合必须经宿主回读确认', async () => {
  const active = new Set(['home', 'network', 'notes', 'projects', 'rss', 'schedule', 'extra'])
  let ignore = true
  /** 接收 method（方法）、path（路径）及 body（可选开关对象），返回模拟宿主应答，意外写入范围触发断言。 */
  async function api(method, path, body) {
    if (method === 'GET') return { status: 200, json: Array.from(active, id => ({ id, enabled: true })) }
    assert.equal(method, 'PUT')
    assert.equal(path, '/api/features/extra')
    assert.equal(body.enabled, false)
    if (!ignore) active.delete('extra')
    return { status: 200, json: {} }
  }
  await assert.rejects(alignDirectoryFeatures(api), /功能组合/)
  ignore = false
  await alignDirectoryFeatures(api)
  active.delete('projects')
  await assert.rejects(alignDirectoryFeatures(api), /功能组合/)
})

/** 无参数、无返回值。核对两代程序共用的文件、归档分布与唯一匹配，意外重复或样本变更时失败。 */
test('跨版本目录只使用非 Git 文件、远端引用与归档', () => {
  const names = new Set()
  let remote = 0, archived = 0
  for (let i = 0; i < size; i++) {
    const row = sharedProject(i)
    names.add(row.name)
    if (row.remote) {
      assert.equal(row.remote, 'https://example.invalid/team/' + row.name + '.git')
      assert.equal(row.archived, false)
      remote++
    }
    if (row.archived) archived++
  }
  assert.equal(names.size, 1000)
  assert.equal(remote, 200)
  assert.equal(archived, 50)
  assert.deepEqual(sharedProject(999), { name: 'q69-0999', remote: '', archived: false })
})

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
  const rounds = [{ ...row, phase: 'cold' },
    ...Array.from({ length: 3 }, () => ({ ...row, phase: 'preheat', ready: { ms: 2000 } })),
    ...Array.from({ length: 100 }, () => ({ ...row }))]
  const report = summarize(rounds)
  assert.equal(report.metrics.warm.max, 30)
  assert.equal(report.metrics.warm.attempts, 100)
  assert.equal(report.metrics.read.p95, 3)
  assert.ok(report.passed)
  // 计划 101 轮却在最后一次关窗时断开，即便已达到最低样本数也不能放行。
  assert.equal(summarize(rounds, 101).passed, false)
  // 原版不生成服务端计时，但网络、按键与实际结果仍须完整。新版必须拒绝缺少读取耗时的同一份样本。
  const page = { ...row.pages[0], read: null }
  const old = rounds.map(sample => ({ ...sample, pages: [page] }))
  const legacy = summarize(old, 100, true)
  assert.ok(legacy.passed)
  assert.equal(legacy.source, 'legacy-list')
  assert.equal(legacy.metrics.read, undefined)
  assert.equal(summarize(old).passed, false)
  assert.equal(summarize([...old.slice(0, -1), { ...row, pages: [] }], 100, true).passed, false)
  assert.equal(summarize([...old.slice(0, -1), { ...row, keyboard: {} }], 100, true).passed, false)
  assert.equal(summarize([...rounds, { phase: 'warm', ready: { failure: 'close' } }], 101).passed, false)
  for (const changed of [{ keyboard: {} }, { pages: [] }, { browserErrors: 1 }, { filter: undefined },
    { ready: { failure: 'timeout' } }, { pages: [{ ...row.pages[0], read: null }] }]) {
    assert.equal(summarize([...rounds.slice(0, -1), { ...row, ...changed }]).passed, false)
  }
})

/** 无参数、无返回值。确认原版超预算仍能对照，构建或采样不匹配时不能依赖预存的汇总值。 */
test('从两份报告的原始导航重算耗时和完整目录字节数', () => {
  const environment = { browser: 'test', cpu: 'test', platform: 'test', release: 'test', arch: 'test', node: 'test',
    cores: 2, memory: 1024, viewport: [1440, 900], enabled: ['home', 'network', 'notes', 'projects', 'rss', 'schedule'] }
  const dataset = { seed: 'projects-directory-shared-v1', size, live: 950, archived: 50, recycled: 0, remote: 200, local: 800 }
  const page = { read: 3, wait: 8, receive: 1, bytes: 512, status: 200 }
  const fast = { ms: 30 }
  const sample = { ready: fast, directory: fast, first: fast, repeat: fast, empty: fast, filter: fast,
    keyboard: { opened: true }, browser: 'test', browserErrors: 0, pages: [page, page] }
  const current = { version: 1, environment: { ...environment, build: 'a'.repeat(64) }, dataset, requested: 100, source: 'list-page',
    rounds: Array.from({ length: 104 }, (_, i) => ({ ...sample, phase: i === 0 ? 'cold' : i <= 3 ? 'preheat' : 'warm' })) }
  const baseline = { ...current, environment: { ...environment, build: 'b'.repeat(64) }, source: 'legacy-list',
    rounds: current.rounds.map(item => ({ ...item, pages: [{ ...page, read: null }], ready: { ms: 1200 } })) }
  const pair = compareDirectory(baseline, current)
  assert.equal(pair.baseline.passed, false)
  assert.equal(pair.current.passed, true)
  assert.equal(pair.current.totalBytes.p95, 1024)
  assert.throws(() => compareDirectory(current, current), /对照条件/)
  assert.throws(() => compareDirectory(baseline, { ...current, dataset: {} }), /对照条件/)
  assert.throws(() => compareDirectory(baseline, { ...current, environment: { ...current.environment, browser: 'other' } }), /对照条件/)
  assert.throws(() => compareDirectory(baseline, { ...current, rounds: current.rounds.slice(1) }), /样本量/)
  current.rounds[2].pages = [{ ...page, read: null }]
  assert.throws(() => compareDirectory(baseline, current), /请求证据/)
})
