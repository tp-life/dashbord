/** 项目目录验收使用固定分布的合成对象。此文件仅由独立验收脚本和自身用例加载，不进入工作台。 */
import { distribution } from './project-distribution.mjs'
export { distribution }
export const size = 1000
export const budgets = Object.freeze({ warm: 1000, first: 300, repeat: 300, empty: 300, filter: 300 })

/** 接收 index（从零开始的整数），返回固定创建操作、名称、元数据与回收意图。越界抛出范围错误。
 * 复用空项目公开接口生成稳定项目标识。远端地址仅作未克隆的元数据，不绑定凭据、工作树或发起克隆。 */
export function fixture(index) {
  if (!Number.isInteger(index) || index < 0 || index >= size) throw new RangeError('项目样本越界')
  const suffix = String(index).padStart(4, '0')
  const name = '目录样本 q69-' + suffix
  const cohort = index % 20
  const meta = {}
  if (cohort === 0) meta.archived = true
  if (cohort >= 2 && cohort <= 5) meta.repo_remote = 'https://example.invalid/team/q69-' + suffix + '.git'
  return {
    create: { operation_id: '00000069-0000-4000-8000-' + String(index + 1).padStart(12, '0'), name },
    meta, recycle: cohort === 1,
  }
}

/** 接收 page（单页计时记录）和 baseline（是否原版），返回网络及服务端证据是否完整，缺失时返回假。 */
export function validDirectoryPage(page, baseline) {
  return page?.status === 200 && Number.isSafeInteger(page.bytes) && page.bytes > 0 &&
    Number.isFinite(page.wait) && page.wait >= 0 && Number.isFinite(page.receive) && page.receive >= 0 &&
    (baseline || (Number.isFinite(page.read) && page.read >= 0))
}

/** 接收 rounds（按导航分组的数组）、requested（计划次数）与 baseline（是否已核验为原版），返回各场景预算判定。预热不计入分位数。
 * 一轮中前置操作失败导致后续场景缺失时，仍保留相应错误数量。目录收齐和首屏可操作分别计量。 */
export function summarize(rounds, requested = 100, baseline = false) {
  const hot = rounds.filter(row => row.phase === 'warm')
  const cold = rounds.filter(row => row.phase === 'cold')
  const metrics = {
    cold: distribution(cold.map(row => row.ready)),
    warm: distribution(hot.map(row => row.ready), budgets.warm),
    directory: distribution(hot.map(row => row.directory)),
  }
  for (const key of ['first', 'repeat', 'empty', 'filter']) {
    metrics[key] = distribution(hot.map(row => row[key]), budgets[key])
  }
  // 只有真正按键打开详情并取得目录读取记录的样本才能作为验收依据。浏览器错误不丢弃也不从均值中扣除。
  const coverage = { keyboardFailures: 0, pageFailures: 0, browserErrors: 0 }
  const pages = []
  for (const row of [...cold, ...hot]) {
    if (row.keyboard?.opened !== true) coverage.keyboardFailures++
    coverage.browserErrors += row.browserErrors || 0
    if (!row.pages?.length || !row.pages.every(page => validDirectoryPage(page, baseline))) coverage.pageFailures++
    if (row.phase === 'warm') pages.push(...(row.pages || []))
  }
  // 浏览器等待包含服务端读取，原始数据与分布分别输出。空组不视为零开销。
  // 原版全量接口未提供服务端读耗时。不能记成零，也不能让当前版借此跳过分页和读耗时核验。
  for (const key of baseline ? ['wait', 'receive'] : ['wait', 'receive', 'read']) {
    metrics[key] = distribution(pages.map(page => ({ ms: page[key] })))
  }
  // 请求超过最低样本数时也要逐轮核对。提前中断后不能仅凭已成功的前一百轮判断达标。
  const passed = hot.length === requested && Object.keys(budgets).every(key => metrics[key].verdict === 'passed') &&
    metrics.cold.valid === 1 && metrics.directory.valid === hot.length && Object.values(coverage).every(n => n === 0)
  return { source: baseline ? 'legacy-list' : 'list-page', metrics, coverage, passed }
}
