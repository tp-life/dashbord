/** 远端运行比较与平台动作的纯规则，不依赖外部账号或平台网络。 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { jobPairs, previousRun, runCommands } from '../src/ciComparison.ts'

const run = { id: 7, revision: 'v', workflow_id: 9, head_branch: 'main', event: 'push',
  head_sha: 'a'.repeat(40), run_attempt: 2, created_at: '2026-12-30T09:00:00Z', status: 'completed', conclusion: 'failure' }

/** 无参数和返回值。跨分支、异工作流、重名矩阵及不受支持的平台误配时断言失败。 */
test('同页相邻运行比较不会把同名矩阵作业强行配对', () => {
  const previous = { ...run, id: 4, head_sha: 'b'.repeat(40) }
  const rows = [run, { ...run, id: 6, head_branch: 'release' }, { ...run, id: 5, workflow_id: 10 }, previous]
  assert.equal(previousRun(rows, run, 'github'), previous)
  assert.equal(previousRun(rows, run, 'gitea'), undefined)
  const pairs = jobPairs([{ name: 'test' }, { name: 'test' }], [{ name: 'test' }, { name: 'build' }])
  assert.equal(pairs[0].ambiguous, true)
  assert.equal(pairs[1].left, undefined)
})

/** 无参数和返回值。无版本、短提交和未知平台必须只读，运行中只能取消，不接受失败重试。 */
test('平台能力与当前运行共同限制操作', () => {
  assert.deepEqual(runCommands('github', run), ['rerun', 'rerun-failed'])
  assert.deepEqual(runCommands('gitlab', run), ['rerun-failed'])
  assert.deepEqual(runCommands('gitea', run), [])
  assert.deepEqual(runCommands('github', { ...run, status: 'in_progress' }), ['cancel'])
  for (const changed of [{ revision: '' }, { head_sha: 'a'.repeat(7) }, { conclusion: 'unknown' }, { run_attempt: 0 }]) {
    assert.deepEqual(runCommands('github', { ...run, ...changed }), [])
  }
})
