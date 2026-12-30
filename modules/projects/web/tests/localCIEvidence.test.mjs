/** 在内存中模拟项目本地检查的预览、启动、窗口恢复与结果复核，不启动进程或连接平台。 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { checkScripts, matchesCheckPreview, matchesCheckResult, matchesCheckRun } from '../src/localCIEvidence.ts'

const script = { id: 'make:verify', name: 'verify', source: 'make', dir: '.', command: 'make verify', long: false }
const original = { project_id: 'p', purpose: 'commit', history: 'plan', script, root: '/repo',
  head: 'a'.repeat(40), branch: 'main', files: 2, digest: 'b'.repeat(64) }
const preview = { ...original, token: 'once' }
const run = { id: 'r', project_id: 'p', script_id: script.id, command: script.command, dir: '.', local_ci: 'commit',
  status: 'success', exit_code: 0 }
const result = { ...original, run_id: run.id }

/** 无参数和返回值。候选不唯一、预览错位、旧宿主缺字段或推送未定位目标时必须拒绝，否则断言失败。 */
test('检查预览对应唯一脚本、项目和本次 Git 操作', () => {
  assert.deepEqual(checkScripts([script]), [script])
  for (const rows of [[script, script], [{ ...script, long: true }], [{ ...script, has_env: true }], null]) {
    assert.throws(() => checkScripts(rows))
  }
  assert.equal(matchesCheckPreview(preview, 'p', 'commit', 'plan', script), true)
  for (const change of [{ project_id: undefined }, { project_id: 'other' }, { purpose: 'amend' }, { history: 'another' },
    { script: { ...script, command: 'make deploy' } }, { token: '' }, { digest: 'short' }, { files: -1 }]) {
    assert.equal(matchesCheckPreview({ ...preview, ...change }, 'p', 'commit', 'plan', script), false)
  }
  const push = { ...preview, purpose: 'push', history: undefined, target: 'origin/main', destination: '/bare' }
  assert.equal(matchesCheckPreview(push, 'p', 'push', undefined, script), true)
  assert.equal(matchesCheckPreview({ ...push, target: '' }, 'p', 'push', undefined, script), false)
})

/** 无参数和返回值。窗口恢复只允许同一运行的成功终态，无效退出码、超时、其他脚本或旧输入被放行时失败。 */
test('恢复后重读原运行，拒绝串用终态与文件摘要', () => {
  assert.equal(matchesCheckRun(run, original, 'r'), true)
  assert.equal(matchesCheckResult(result, original, run), true)
  for (const change of [{ id: 'other' }, { project_id: 'other' }, { script_id: 'other' }, { command: 'make deploy' },
    { local_ci: 'manual' }, { timed_out: true }, { status: 'cancelled' }, { status: 'running' }, { exit_code: 1 }]) {
    assert.equal(matchesCheckResult(result, original, { ...run, ...change }), false)
  }
  for (const change of [{ token: 'replay' }, { history: undefined }, { purpose: 'push' }, { project_id: 'other' },
    { run_id: 'other' }, { digest: 'c'.repeat(64) }, { files: 3 }, { root: '/other' }, { branch: 'other' },
    { head: 'c'.repeat(40) }, { destination: '/wrong' }, { script: { ...script, dir: 'sub' } }]) {
    assert.equal(matchesCheckResult({ ...result, ...change }, original, run), false)
  }
})
