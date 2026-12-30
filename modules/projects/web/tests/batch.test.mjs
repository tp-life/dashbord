/** 项目批量操作的纯函数回归，使用合成目标，无需宿主、网络及真实用户配置。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { batchCounts, batchOutcome, pullReport, retryPulls, batchTarget, canPull, previewStillCurrent, sameTargets, visibleSelection } from '../src/batchTargets.ts'

/** 无参数。返回独立的模拟项目对象，可安全改动版本及工作区状态，不抛异常。 */
function project() {
  return {
    id: 'a', updated_at: 'v1', local_dir: '/local/project', archived: false,
    git: { is_repo: true, branch: 'main', head_sha: 'abc', upstream: 'origin/main', behind: 2, ahead: 0, changed: 0, untracked: 0 },
  }
}

/** 无参数或返回值。选择范围包含隐藏目标、顺序错误、漏项或空选变全选时断言失败。 */
test('筛选和刷新后只保留可见选择，回执必须与预览逐项对应', () => {
  const a = project()
  const b = { ...a, id: 'b' }
  const both = new Set(['b', 'a'])
  assert.deepEqual(visibleSelection([a], both), [a])
  assert.deepEqual(visibleSelection([a, b], new Set()), [])
  assert.deepEqual(visibleSelection([a, b], both), [a, b])
  assert.equal(sameTargets([a, b], [a, b]), true)
  assert.equal(sameTargets([a, b], [b, a]), false)
  assert.equal(sameTargets([a, b], [a]), false)
  assert.equal(sameTargets([], []), false)
})

/** 无参数或返回值。预览后刷新改变请求、归档携带仓库字段或泄露设备目录时断言失败。 */
test('请求冻结项目版本，只有拉取绑定 Git 位置', () => {
  const a = project()
  const archive = batchTarget('archive', a)
  const pull = batchTarget('pull_behind', a)
  a.updated_at = 'v2'
  a.git.branch = 'other'
  assert.deepEqual(archive, { id: 'a', updated_at: 'v1' })
  assert.deepEqual(pull, { id: 'a', updated_at: 'v1', branch: 'main', head_sha: 'abc', upstream: 'origin/main', behind: 2 })
})

/** 无参数或返回值。任何无法安全快进的缓存进入预览时断言失败。 */
test('排除归档、未绑定、脏工作区、分叉和状态不明的项目', () => {
  const a = project()
  assert.equal(canPull(a), true)
  for (const change of [{ archived: true }, { local_dir: '' }, { git: undefined }]) {
    assert.equal(canPull({ ...a, ...change }), false)
  }
  for (const change of [
    { changed: 1 }, { untracked: 1 }, { conflicted: 1 }, { ahead: 1 }, { behind: 0 },
    { error: 'offline' }, { is_repo: false }, { branch: '' }, { upstream: '' }, { head_sha: '' }, { detached: true },
  ]) {
    assert.equal(canPull({ ...a, git: { ...a.git, ...change } }), false)
  }
})

/** 无参数及返回值。预览期间隐藏、离开、改版、切换分支或出现本机改动仍能执行时断言失败。 */
test('确认时仍需核对当前可见目标及分支状态', () => {
  const a = project()
  const archive = [batchTarget('archive', a)]
  const pull = [batchTarget('pull_behind', a)]
  assert.equal(previewStillCurrent('archive', archive, [a]), true)
  assert.equal(previewStillCurrent('archive', archive, []), false)
  assert.equal(previewStillCurrent('archive', archive, [{ ...a, updated_at: 'v2' }]), false)
  assert.equal(previewStillCurrent('pull_behind', pull, [a]), true)
  for (const delta of [{ branch: 'new' }, { head_sha: 'new' }, { changed: 1 }, { behind: 3 }]) {
    assert.equal(previewStillCurrent('pull_behind', pull, [{ ...a, git: { ...a.git, ...delta } }]), false)
  }
})

/** 无参数和返回值。跳过、待登记、旧协议模糊失败与已完成目标被误纳入重试时断言失败。 */
test('批次仅重试同版本、相同工作区基线且仍可见的明确失败项', () => {
  const outcomes = ['success', 'skipped', 'pending_sync', 'unconfirmed', 'failed', 'failed']
  const projects = outcomes.map((_, i) => ({ ...project(), id: String(i) }))
  const entries = projects.map((p, i) => ({ target: batchTarget('pull_behind', p), name: p.id, outcome: outcomes[i], directory: p.local_dir, group: p.id }))
  const report = { action: 'pull_behind', entries }
  assert.equal(batchCounts(entries).counts.failed, 2)
  assert.equal(batchOutcome({ ok: false }), 'unconfirmed')
  assert.equal(batchOutcome({ ok: true, outcome: 'failed' }), 'unconfirmed')
  assert.equal(batchOutcome({ ok: false, outcome: 'pending_sync' }), 'pending_sync')
  assert.deepEqual(retryPulls(report, projects.slice(0, 5)), [projects[4]])
  assert.deepEqual(retryPulls(report, [{ ...projects[4], local_dir: '/other' }]), [])
  const merged = pullReport(report, [entries[0], { ...entries[4], outcome: 'success' }])
  assert.deepEqual(merged.entries.map(e => e.outcome), [...outcomes.slice(0, 4), 'success', 'failed'])
  entries[5].group = entries[3].group
  assert.deepEqual(retryPulls(report, projects), [projects[4]])
  entries[5].group = '5'
  projects[4].git.branch = 'other'
  projects[5].updated_at = 'v2'
  assert.deepEqual(retryPulls(report, projects), [])
  assert.deepEqual(retryPulls({ ...report, action: 'archive' }, projects), [])
})
