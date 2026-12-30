/** Q69 冷启动测量的离线规则用例。使用合成时钟和匿名页面计数，不访问宿主或用户工作台。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { startupTimes, summarizeStartup } from './project-startup-samples.mjs'

const timing = { origin: 100000, hostMs: 300, chromeMs: 200, receivedMs: 1750 }
const page = {
  navigationOrigin: 100350, browser: '149', ready: { ms: 420 }, directory: { ms: 1300 },
  pages: [{ status: 200, bytes: 1200, wait: 12, receive: 1, read: 8 }],
}

/** 无参数和返回值。若并发启动被重复累加、混入轮询延迟或写入绝对时间戳则断言失败。 */
test('按导航时间原点对齐首屏与全量目录，排除采集端轮询等待', () => {
  assert.deepEqual(startupTimes(timing, page, false), {
    hostMs: 300, chromeMs: 200, navigationMs: 350, readyMs: 420, directoryMs: 1300,
    firstMs: 770, fullMs: 1650, pages: 1, bytes: 1200,
  })
})

/** 无参数和返回值。重叠的时钟、倒置的绘制、缺少请求和失败响应被接受时抛出断言错误。 */
test('时间边界不可信或目录网络证据不完整时拒绝计时', () => {
  for (const invalid of [
    { navigationOrigin: 100290 }, { navigationOrigin: 100451 }, { ready: { ms: 1301 } },
    { directory: { failure: 'timeout' } }, { pages: [] }, { pages: [{ ...page.pages[0], status: 500 }] },
  ]) assert.throws(() => startupTimes(timing, { ...page, ...invalid }, false))
  // 旧接口不提供服务端读取时间，只有旧版标识明确时可省略该字段。
  const legacy = { ...page, pages: [{ ...page.pages[0], read: null }] }
  assert.throws(() => startupTimes(timing, legacy, false))
  assert.equal(startupTimes(timing, legacy, true).firstMs, 770)
})

/** 无参数和返回值。失败样本、缺测或数量不足被误判成完整分布时抛出断言错误。 */
test('首轮计入冷启动分布，整批失败和缺测分别记录', () => {
  const sample = { ...startupTimes(timing, page, false), cpuMs: 0, rssBytes: 2048 }
  const rows = Array.from({ length: 100 }, (_, index) => ({ ...sample, cpuMs: 100 - index }))
  const summary = summarizeStartup(rows, 100)
  assert.equal(summary.complete, true)
  assert.deepEqual(summary.values.cpuMs, { p50: 50, p95: 95, max: 100 })
  assert.equal(summarizeStartup(rows.slice(0, 5), 5).complete, false)
  const failed = summarizeStartup([sample, { failure: 'timeout' }, { ...sample, rssBytes: 0 }], 100)
  assert.equal(failed.complete, false)
  assert.equal(failed.valid, 1)
  assert.equal(failed.failed, 2)
  assert.equal(failed.missing, 97)
})
