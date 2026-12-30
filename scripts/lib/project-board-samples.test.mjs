/** 看板采样的固定协议样本与统计边界。只检查数据构造和判定规则，不启动应用或浏览器。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { boardTask, groupSize } from './project-board-fixture.mjs'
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
        period: 16, worstGap: 33, missedFrames: 1, longTasks: [{ start: 30, duration: 60 }],
        layout: { ms: 1 }, paint: { ms: i + 1 }, submit: { ms: 10 }, receipt: { ms: conflict ? 230 : 30 },
        settled: { ms: 310 }, rollback: conflict ? { ms: 35 } : undefined,
      })
    }
  }
  return rounds
}

/** 无参数或返回值。预热不能混入分位数，超过单次预算的尾部样本不能被 P95 遮蔽，错误判定时断言失败。 */
test('独立统计两条路径的绘制、长任务、帧间隔与失败复位', () => {
  const rows = samples()
  rows.push({ phase: 'preheat', scenario: 'commit', failure: 'timeout' })
  const { scenarios, passed } = summarizeBoard(rows, 100)
  assert.equal(passed, true)
  assert.equal(scenarios.commit.metrics.paint.p95, 95)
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
    { status: 200 }, { writes: 2 }, { persisted: false }, { browserErrors: 1 }, { period: 0 },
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
