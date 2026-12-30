/** 看板采样的固定协议样本与统计边界。只检查数据构造和判定规则，不启动应用或浏览器。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { boardTask, boardTaskFields, groupSize } from './project-board-fixture.mjs'
import { boardComparisonReport, checkSharedBoard } from './project-board-comparison.mjs'
import { boardRoute } from './project-board-route.mjs'
import { summarizeBoard } from './project-board-samples.mjs'

/** 无参数或返回值。样本总量、跨项目关系、列分布或固定操作号发生变化时断言失败。 */
test('十万任务内有独立的万卡看板和可复现的关系分布', () => {
  let total = 0
  const ids = new Set()
  const columns = { todo: 0, doing: 0, done: 0 }
  let children = 0
  let dependencies = 0
  for (let group = 0; group < 1000; group++) {
    total += groupSize(group)
    for (let n = 1; n <= groupSize(group); n++) {
      const task = boardTask(group, n, 'parent', 'external')
      ids.add(task.operation_id)
      if (group) continue
      columns[task.status]++
      if (task.work?.parent_task_id === 'parent') children++
      if (task.dependency_edit?.task_ids[0] === 'external') dependencies++
    }
  }
  assert.equal(total, 100000)
  assert.equal(ids.size, total)
  assert.deepEqual(columns, { todo: 8000, doing: 1000, done: 1000 })
  assert.equal(children, 100)
  assert.equal(dependencies, 100)
  assert.throws(() => boardTask(0, 99, 'parent'))
  assert.throws(() => groupSize(1000), RangeError)
})

/** 无参数，返回独立的两组各一百轮统计输入。时间和状态仅代表合成用例，不作为浏览器验收结论。 */
function samples() {
  const rounds = []
  for (const scenario of ['commit', 'conflict']) {
    const conflict = scenario === 'conflict'
    for (let i = 0; i < 100; i++) {
      rounds.push({
        phase: 'sample', scenario, browserErrors: 0, writes: 1, persisted: true, status: conflict ? 409 : 200,
        period: 16, worstGap: 33, missedFrames: 1, requestBytes: 400 + i, longTasks: [{ start: 30, duration: 60 }],
        layout: { ms: 1 }, paint: { ms: i + 1 }, submit: { ms: 10 }, receipt: { ms: conflict ? 230 : 30 },
        settled: { ms: 310 }, rollback: conflict ? { ms: 35 } : undefined,
      })
    }
  }
  return rounds
}

/** 无参数，返回测试完成信号。旧版列标识缺省时应按状态还原，串列、重号、漏卡或构建代际不符必须拒绝。 */
test('看板升级保留原任务身份与列内顺序', async () => {
  const counts = { todo: 0, doing: 0, done: 0 }
  const scope = { project: 'p0', ids: [] }
  const tasks = []
  for (let number = 1; number <= 10000; number++) {
    const row = boardTaskFields(0, number)
    const id = 't' + number
    scope.ids.push(id)
    counts[row.status]++
    tasks.push({ ...row, id, number, project_id: scope.project, sort_order: counts[row.status] })
  }
  const list = Array.from({ length: 1000 }, (_, index) => ({ id: 'p' + index }))
  /** 接收 method 和 path（请求方式与路径字符串），返回新版目录和合成计划应答。意外写请求触发断言。 */
  async function api(method, path) {
    assert.equal(method, 'GET')
    return { status: 200, json: path.endsWith('/plan') ? { tasks } : list }
  }
  await checkSharedBoard(api, scope, false)
  await assert.rejects(checkSharedBoard(api, scope, true), /代际/)
  const last = tasks.at(-1)
  for (const change of [{ column_id: 'todo' }, { number: 1 }, { id: 't1' }, { sort_order: 2 }]) {
    tasks[tasks.length - 1] = { ...last, ...change }
    await assert.rejects(checkSharedBoard(api, scope, false), /身份/)
  }
  tasks.pop()
  await assert.rejects(checkSharedBoard(api, scope, false), /任务数/)
})

/** 无参数、无返回值。原版超预算仍可作为对照。缺页、不同浏览器、漏采、错误回执或新版单轮超限都必须失败。 */
test('旧版超限不掩盖对照中的证据缺失和新版退化', () => {
  const enabled = ['projects']
  const rows = samples().slice(0, 100).map(row => ({ ...row, browser: 'chrome', requestBytes: 400 }))
  const rounds = [...rows.slice(0, 3).map(row => ({ ...row, phase: 'preheat' })), ...rows]
  const current = { enabled, rounds }
  const old = { enabled, rounds: rounds.map(row => ({ ...row, paint: { ms: 200 }, requestBytes: 312025 })) }
  /** 接收两组原始样本和目标次数，返回模拟构建的报告。校验异常由外层测试捕获。 */
  function compare(baseline, candidate, count = 100) {
    return boardComparisonReport('a'.repeat(64), 'b'.repeat(64), 10, count, baseline, candidate)
  }
  assert.equal(compare(old, current, 101).passed, false)
  assert.equal(compare(old, { ...current, enabled: ['projects', 'extra'] }).passed, false)
  assert.equal(compare(current, old).passed, false)
  const report = compare(old, current)
  assert.ok(report.passed)
  assert.equal(report.baseline.summary.excess, 100)
  assert.equal(report.candidate.summary.metrics.paint.p95, 95)
  assert.throws(() => boardComparisonReport('a'.repeat(64), 'a'.repeat(64), 10, 100, old, current), /构建/)
  for (const changed of [{ requestBytes: 0 }, { paint: null }, { persisted: false }, { browser: 'different' }, { writes: 2 }, { phase: 'sample' }]) {
    const invalid = { enabled, rounds: [{ ...old.rounds[0], ...changed }, ...old.rounds.slice(1)] }
    assert.equal(compare(invalid, current).passed, false)
  }
})

/** 无参数或返回值。预热不能混入分位数，超过单次预算的尾部样本不能被 P95 遮蔽，错误判定时断言失败。 */
test('独立统计两条路径的绘制、长任务、帧间隔与失败复位', () => {
  const rows = samples()
  rows.push({ phase: 'preheat', scenario: 'commit', failure: 'timeout' })
  const { scenarios, passed } = summarizeBoard(rows, 100)
  assert.equal(passed, true)
  assert.equal(scenarios.commit.metrics.paint.p95, 95)
  assert.deepEqual(scenarios.commit.metrics.requestBytes, { valid: 100, missing: 0, p50: 449, p95: 494, max: 499 })
  assert.equal(scenarios.conflict.metrics.rollback.p50, 35)
  assert.equal(scenarios.commit.longTasks, 100)
  assert.equal(scenarios.conflict.missedFrames, 100)
  rows[99].paint.ms = 101
  const slow = summarizeBoard(rows, 100)
  assert.equal(slow.scenarios.commit.excess, 1)
  assert.equal(slow.passed, false)
})

/** 无参数或返回值。缺少真实冲突、复位、帧数据、写入回执或持久化证据时必须失败，超时及提前停止应保留缺失数。 */
test('拒绝漏采、错误目标、重复提交与未曾展示的复位', () => {
  const rows = samples()
  for (const patch of [
    { status: 200 }, { writes: 2 }, { persisted: false }, { browserErrors: 1 }, { period: 0 }, { requestBytes: 0 },
    { paint: undefined }, { rollback: undefined }, { rollback: { ms: 90 } }, { receipt: { ms: 20 }, paint: { ms: 30 } },
  ]) {
    const changed = rows.slice()
    changed[100] = { ...rows[100], ...patch }
    assert.equal(summarizeBoard(changed, 100).passed, false)
  }
  rows[0] = { phase: 'sample', scenario: 'commit', failure: 'timeout' }
  const report = summarizeBoard(rows.slice(0, -2), 100)
  assert.equal(report.scenarios.commit.metrics.paint.timeouts, 1)
  assert.equal(report.scenarios.conflict.missing, 2)
  assert.equal(report.passed, false)
})

/** 无参数或返回值。隔离上下文中断会提前停采。即使前一百轮达标，也必须保留中断分类并拒绝放行。 */
test('看板页面释放失败保留前序耗时并标出另一组缺测', () => {
  const rounds = samples()
  rounds.push({ phase: 'sample', scenario: 'commit', failure: 'context' })
  const { scenarios, passed } = summarizeBoard(rounds, 101)
  assert.equal(scenarios.commit.metrics.paint.valid, 100)
  assert.equal(scenarios.commit.failures.context, 1)
  assert.equal(scenarios.conflict.missing, 1)
  assert.equal(passed, false)
})

/** 无参数与返回值。独立按样本编号构造首尾和跨列结果，隐藏任务相互换位、锚点方向错误或重复卡片时必须拒绝。 */
test('万卡看板双向长距离和筛选跨列都核对完整顺序', () => {
  const rows = Array.from({ length: 10000 }, (_, index) => {
    const number = index + 1
    const fields = boardTaskFields(0, number)
    return { ...fields, id: String(number), number, project_id: 'p', column_id: fields.status, sort_order: number * 2 }
  })
  const down = boardRoute(rows, 'p', 'distance', false)
  const unchanged = boardRoute(rows, 'p', 'conflict', false)
  const swap = boardRoute(rows, 'p', 'commit', false)
  const exchanged = rows.map(row => ({ ...row }))
  exchanged[0].sort_order = 5
  assert.equal(unchanged.persisted(rows), true)
  assert.equal(unchanged.persisted(exchanged), false)
  assert.equal(swap.persisted(exchanged), true)
  exchanged[9999].number = 11000
  assert.equal(swap.persisted(exchanged), false)
  exchanged[9999].number = 10000
  exchanged[9999].sort_order = 1
  assert.equal(swap.persisted(exchanged), false)
  assert.equal(down.card, '1')
  assert.equal(down.anchor, '9999')
  assert.equal(down.after, true)
  const tail = rows.slice()
  tail[0] = { ...tail[0], sort_order: 20001 }
  assert.ok(down.persisted(tail))
  assert.ok(boardRoute(tail, 'p', 'distance', true).persisted(rows))

  // 第一张高优先级进行中卡片为 #15，之前有隐藏的 #5。移动 #3 必须落在这两项之间。
  const forward = boardRoute(rows, 'p', 'filtered', false)
  assert.equal(forward.card, '3')
  assert.equal(forward.anchor, '15')
  assert.equal(forward.hidden, 500)
  const moved = rows.slice()
  moved[2] = { ...moved[2], status: 'doing', column_id: 'doing', sort_order: 29 }
  assert.ok(forward.persisted(moved))
  const back = boardRoute(moved, 'p', 'filtered', true)
  assert.equal(back.anchor, '7')
  const restored = rows.slice()
  restored[2] = { ...restored[2], sort_order: 13 }
  assert.ok(back.persisted(restored))
  moved[0] = { ...moved[0], sort_order: 5 }
  assert.equal(forward.persisted(moved), false)
  moved[0] = moved[1]
  assert.throws(() => forward.persisted(moved), /身份/)
})

/** 无参数与返回值。缺少方向、滚动距离或真实隐藏项时，即使耗时和回执合格也不允许标记通过。 */
test('长列和跨列采样拒绝原地拖动、缺少筛选和单向重复', () => {
  const names = ['distance', 'filtered']
  const rows = samples().map((row, i) => ({ ...row, status: 200, scenario: names[Math.floor(i / 100)],
    reverse: i % 2 === 0, scrollPixels: 150000, viewportHeight: 900, hidden: 500 }))
  assert.ok(summarizeBoard(rows, 100, names).passed)
  rows[0].scrollPixels = 300
  rows[1].reverse = true
  rows[100].hidden = 0
  const result = summarizeBoard(rows, 100, names)
  assert.equal(result.passed, false)
  assert.deepEqual(result.scenarios.distance.failures, { distance: 1, direction: 1 })
  assert.deepEqual(result.scenarios.filtered.failures, { filter: 1 })
})
