/** 远端运行比较与平台动作的纯规则，不依赖外部账号或平台网络。 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { checkRunPage, exactRun, jobPairs, matchesApproval, matchesDispatch, previousRun, runCommands, sameAttempt } from '../src/ciComparison.ts'

const run = { id: 7, revision: 'v', workflow_id: 9, head_branch: 'main', event: 'push',
  head_sha: 'a'.repeat(40), run_attempt: 2, created_at: '2026-12-30T09:00:00Z', status: 'completed', conclusion: 'failure' }

/** 无参数和返回值。跨分支、异工作流、重名矩阵及不受支持的平台误配时断言失败。 */
test('同页相邻运行比较不会把同名矩阵作业强行配对', () => {
  const previous = { ...run, id: 4, head_sha: 'b'.repeat(40) }
  const rows = [run, { ...run, id: 6, head_branch: 'release' }, { ...run, id: 5, workflow_id: 10 }, previous]
  assert.equal(previousRun(rows, run, 'github'), previous)
  assert.equal(previousRun(rows, run, 'gitea'), undefined)
  assert.equal(previousRun([run, { ...previous, id: 2 ** 53 }, previous], run, 'github'), undefined)
  const pairs = jobPairs([{ name: 'test' }, { name: 'test' }], [{ name: 'test' }, { name: 'build' }])
  assert.equal(pairs[0].ambiguous, true)
  assert.equal(pairs[1].left, undefined)
})

/** 无参数和返回值。读取失败、数字舍入、重复编号、分支变化或尝试切换后继续确认均视为失败。 */
test('确认仅对刷新后仍唯一的同一次运行有效', () => {
  assert.equal(sameAttempt([{ ...run }], run), true)
  assert.equal(sameAttempt(null, run), false)
  assert.equal(sameAttempt([run, run], run), false)
  for (const change of [{ task_object_id: '8' }, { head_sha: 'f'.repeat(40) }, { run_attempt: 3 },
    { status: 'queued' }, { conclusion: 'success' }, { updated_at: 'later' }, { revision: 'next' }, { head_branch: 'test' }, { workflow_id: 10 }]) {
    assert.equal(sameAttempt([{ ...run, ...change }], run), false)
  }
})

/** 无参数和返回值。无版本、短提交和未知平台必须只读，运行中只能取消，不接受失败重试。 */
test('平台能力与当前运行共同限制操作', () => {
  assert.deepEqual(runCommands('github', run), ['rerun', 'rerun-failed'])
  assert.deepEqual(runCommands('gitlab', run), ['rerun-failed'])
  assert.deepEqual(runCommands('gitea', run), [])
  assert.deepEqual(runCommands('github', { ...run, status: 'in_progress' }), ['cancel'])
  for (const changed of [{ revision: '' }, { head_sha: 'a'.repeat(7) }, { conclusion: 'unknown' }, { run_attempt: 0 }, { workflow_id: 2 ** 53 }, { run_attempt: 1.5 }]) {
    assert.deepEqual(runCommands('github', { ...run, ...changed }), [])
  }
})

/** 无参数和返回值。来源错位、编号歧义、计划混入其他提交或舍入后仍可执行操作时断言失败。 */
test('运行页核对绑定和完整提交，保留大编号的精确原文', () => {
  const page = { source: 'repo', provider: 'github', runs: [run] }
  const selection = { sha: run.head_sha, target: 'plan' }
  assert.equal(checkRunPage(page, 'repo', 'github', selection), page)
  for (const change of [{ source: 'other' }, { provider: 'gitlab' }, { provider: undefined }, { runs: null },
    { runs: [run, run] }, { runs: [{ ...run, task_object_id: '8' }] }, { runs: [{ ...run, id: 2 ** 53 }] },
    { runs: [{ ...run, head_sha: 'b'.repeat(40) }] }]) {
    assert.throws(() => checkRunPage({ ...page, ...change }, 'repo', 'github', selection), /来源|编号|提交/)
  }
  const rows = ['9007199254740992', '9007199254740993'].map(id => ({ ...run, id: Number(id), task_object_id: id }))
  assert.equal(checkRunPage({ ...page, runs: rows }, 'repo', 'github').runs.length, 2)
  for (const row of rows) assert.equal(exactRun(row), false)
})

/** 无参数和返回值。旧宿主漏回显或预览指向同号的其他操作、来源或工作流时必须拒绝，否则断言失败。 */
test('重试和手动触发仅接受当前选择的预览', () => {
  const repository = 'https://forge.invalid/team/demo'
  const preview = { approval: 'ticket', source: 'repo', repository, action: 'rerun', revision: run.revision,
    run_id: run.id, sha: run.head_sha, branch: run.head_branch, attempt: run.run_attempt }
  assert.equal(matchesApproval(preview, 'repo', run, 'rerun', repository), true)
  assert.equal(matchesApproval(preview, 'repo', run, 'rerun', undefined), false)
  for (const change of [{ repository: undefined }, { repository: repository + '-other' }, { approval: ' ' }, { source: undefined }, { source: 'other' }, { revision: 'v2' },
    { action: 'cancel' }, { run_id: 8 }, { sha: '' }, { branch: 'test' }, { attempt: 1 }]) {
    assert.equal(matchesApproval({ ...preview, ...change }, 'repo', run, 'rerun', repository), false)
  }
  const input = { source: 'repo', workflow: 'ci.yml', ref: 'main', inputs: {} }
  const dispatch = { approval: 'ticket', source: 'repo', provider: 'github', repository: 'team/demo', workflow: 'ci.yml', ref: 'main' }
  assert.equal(matchesDispatch(dispatch, input, 'github', 'team/demo'), true)
  for (const change of [{ source: undefined }, { provider: 'gitlab' }, { repository: 'team/other' }, { workflow: 'build.yml' }, { ref: 'test' }]) {
    assert.equal(matchesDispatch({ ...dispatch, ...change }, input, 'github', 'team/demo'), false)
  }
})
