/** Q69 冷启动计时。启动时钟来自本机 Node 进程，页面时钟来自独立浏览器，原始时间戳仅用于校准，不进入报告。 */
import { ranks } from './project-distribution.mjs'
import { validDirectoryPage } from './project-directory-samples.mjs'

/** 接收 timing（启动后各事件的毫秒偏移、起始时间戳）、page（浏览器采样对象）与 baseline（是否旧版）。
 * 返回同一启动原点下的首屏与完整目录耗时。时钟不一致、缺少请求或焦点验证时拒绝本轮，避免用零填充。 */
export function startupTimes(timing, page, baseline) {
  const { origin, hostMs, chromeMs, receivedMs } = timing
  const navigationMs = page?.navigationOrigin - origin
  const readyMs = page?.ready?.ms
  const directoryMs = page?.directory?.ms
  if (![origin, hostMs, chromeMs, navigationMs, readyMs, directoryMs, receivedMs].every(value => Number.isFinite(value) && value > 0) ||
      navigationMs < Math.max(hostMs, chromeMs) || directoryMs < readyMs || navigationMs + directoryMs > receivedMs ||
      page.ready.failure || page.directory.failure) throw new Error('启动时钟或页面终点不一致')
  if (!page.browser || !Array.isArray(page.pages) || !page.pages.length ||
      !page.pages.every(item => validDirectoryPage(item, baseline))) throw new Error('缺少完整目录请求证据')
  return {
    hostMs, chromeMs, navigationMs, readyMs, directoryMs,
    firstMs: navigationMs + readyMs, fullMs: navigationMs + directoryMs,
    pages: page.pages.length, bytes: page.pages.reduce((sum, item) => sum + item.bytes, 0),
  }
}

/** 接收 rounds（单版本按时间顺序的记录数组）与 requested（预期轮数整数），返回原始单位的最近秩统计。
 * 冷启动没有热缓存的一秒门槛。失败或提前停止时保留有效观测，但不能据此宣称对照完整。 */
export function summarizeStartup(rounds, requested) {
  const metrics = ['hostMs', 'chromeMs', 'navigationMs', 'readyMs', 'directoryMs', 'firstMs', 'fullMs', 'rssBytes', 'cpuMs', 'pages', 'bytes']
  const valid = rounds.filter(row => !row.failure && metrics.every(key => Number.isFinite(row[key]) &&
    (key === 'cpuMs' ? row[key] >= 0 : row[key] > 0)))
  const values = {}
  for (const key of metrics) values[key] = ranks(valid.map(row => row[key]))
  return {
    valid: valid.length, failed: rounds.length - valid.length, missing: requested - rounds.length,
    complete: requested >= 100 && valid.length === requested && rounds.length === requested, values,
  }
}
