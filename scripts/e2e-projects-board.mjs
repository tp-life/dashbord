#!/usr/bin/env node
/** Q69 万卡拖动采样只写入本轮临时宿主。每轮独立浏览器上下文，令失败草稿和离线状态无法进入下一轮。 */
import { runProjectSample } from './lib/project-sampling.mjs'
import { prepareBoard } from './lib/project-board-fixture.mjs'
import { armBoard, openBoard } from './lib/project-board-browser.mjs'
import { boardRoute } from './lib/project-board-route.mjs'
import { summarizeBoard } from './lib/project-board-samples.mjs'
import { runBoardComparison } from './lib/project-board-comparison.mjs'

/** 接收 browser（独立浏览器）、base（临时宿主根地址）、project（样本标识）、conflict（过期版本）、pair（对照范围）和 route（可选的长距离或筛选路径）。
 * 返回单次交互记录。超时、定位失败及协议错误分别留档，协议异常正文不进入报告。独立上下文销毁失败中止本次运行。 */
async function sample(browser, base, project, conflict, pair, route) {
  const errors = browser.errors.length
  let tab
  try {
    tab = await browser.tab(base + '/#projects/' + encodeURIComponent(project), { isolated: true, wait: 0 })
    const ready = await tab.until('(' + openBoard.toString() + ')(' + JSON.stringify(project) + ',' + !!pair?.baseline + ')', 30000)
    if (ready !== true) return { failure: 'navigation' }
    const args = [JSON.stringify(project), conflict, JSON.stringify(pair ?? null), JSON.stringify(route ?? null), boardRoute.toString()]
    const coords = await tab.eval('(' + armBoard.toString() + ')(' + args.join(',') + ')')
    if (!coords?.start || (!coords.end && !coords.scroll)) return { failure: 'geometry' }
    await tab.dragCard(coords.start, coords.scroll ? () => tab.eval('window.__boardScroll()') : coords.end)
    const result = await tab.until('window.__boardResult', 26000)
    if (!result || result.__error) return { failure: 'timeout' }
    return { ...result, browserErrors: browser.errors.length - errors }
  } catch {
    // 上下文创建到一半就断线时没有标签句柄，无法确认已经清理。停止整批，避免孤儿页面干扰下一轮。
    if (!tab) throw new Error('无法建立独立看板页面')
    return { failure: 'protocol' }
  } finally {
    if (tab) {
      const reply = await tab.close()
      if (!reply?.result) throw new Error('浏览器未确认释放看板上下文')
    }
  }
}

/** 接收 browser（临时浏览器）、base（本轮工作台地址）、scope（样本范围）和 count（每场景正式次数）。
 * 返回原始轮次与分组汇总。正常与冲突交替，冲突不写入新位置。连续三次同场景异常停止，保留缺失计数。 */
async function collect(browser, base, scope, count) {
  const rounds = []
  // 冲突轮复用同列基线，远距离和筛选轮各自连续往返。分组隔离，防止跨列改变待办数量后污染同列样本。
  const batches = scope.pair ? [['commit']] : [['commit', 'conflict'], ['distance'], ['filtered']]
  sampling: for (const batch of batches) {
    const consecutive = Object.fromEntries(batch.map(name => [name, 0]))
    for (let i = 0; i < count + 3; i++) {
      const phase = i < 3 ? 'preheat' : 'sample'
      for (const scenario of batch) {
        const route = scenario === 'distance' || scenario === 'filtered' ? { scenario, reverse: i % 2 === 1 } : undefined
        let row
        try {
          row = await sample(browser, base, scope.project, scenario === 'conflict', scope.pair, route)
        } catch {
          // 上下文建立或释放失败后不能复用浏览器。保留此前的耗时与本轮失败，剩余次数由汇总器计为缺测。
          rounds.push({ phase, scenario, failure: 'context' })
          break sampling
        }
        rounds.push({ phase, scenario, ...row })
        consecutive[scenario] = row.failure || row.browserErrors ? consecutive[scenario] + 1 : 0
      }
      if (Object.values(consecutive).some(n => n >= 3)) break
    }
  }
  const summary = summarizeBoard(rounds, count, batches.flat())
  return { rounds, summary: scope.pair ? summary.scenarios.commit : summary }
}

if (process.argv.length === 4 && process.argv[3].startsWith('--compare=')) {
  await runBoardComparison(process.argv[3].slice('--compare='.length), process.argv[2], collect)
} else if (process.argv.length > 3) {
  throw new Error('看板对照需要指定 --compare=旧版工作台')
} else {
  await runProjectSample(prepareBoard, collect)
}
