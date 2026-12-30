/** 版本预览只接受同仓库、相同提交和所有选项均未变化的完整计划。 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { checkReleaseCenter, checkReleasePreview, checkReleaseExecution, checkReleaseReceipt, nextPrerelease, refreshedReleaseProblem, resumeProblem, releaseGoal, validReleaseVersion, ReleaseSnapshotError } from '../src/releaseIntent.ts'

/** 无参数和返回值。可见周期恢复只接受相同来源及仍存在的计划，写回执必须与本次确认的目标一致。 */
test('版本预览恢复及回执不会移交给不同仓库或提交', () => {
  const saved = { request_id: 'first', version: 'v1.0.0', sha: 'a'.repeat(40), target: 'b'.repeat(64), notes: '说明', push: true }
  const before = { source_key: 'first', target: saved.target, head_sha: saved.sha, branch: 'main', history: [saved] }
  assert.equal(refreshedReleaseProblem(before, { ...before, tags: [] }, saved), '')
  for (const change of [{ source_key: 'second' }, { head_sha: 'c'.repeat(40) }, { branch: 'next' }, { history: [] }]) {
    assert.ok(refreshedReleaseProblem(before, { ...before, ...change }, saved))
  }
  const id = 'e'.repeat(64)
  const receipt = { request_id: saved.request_id, project_id: 'p', target: saved.target, sha: saved.sha, tag: saved.version }
  checkReleaseReceipt('p', saved, receipt, id)
  assert.throws(() => checkReleaseReceipt('p', saved, receipt, ''))
  assert.throws(() => checkReleaseReceipt('p', saved, receipt, [id]))
  for (const change of [{ request_id: undefined }, { request_id: 'second' }, { project_id: 'q' }, { target: 'other' }, { sha: 'other' }, { tag: 'v1.1.0' }]) {
    assert.throws(() => checkReleaseReceipt('p', saved, { ...receipt, ...change }, id))
  }
})

/** 无参数和返回值。跨项目预览、原计划选项不完整或缺少服务端来源时必须阻断表单。 */
test('预览只载入同一项目下的完整计划', () => {
  const saved = { project_id: 'p', target: 'a'.repeat(64), sha: 'b'.repeat(40), version: 'v1.2.3', notes: '说明',
    push: true, create_release: true, draft: true, prerelease: false }
  const plan = { project_id: 'p', source_key: 'c'.repeat(64), target: saved.target, head_sha: saved.sha, branch: '',
    tags: [], tag_workflows: [], history: [saved], suggestions: {}, suggested: '', changelog: '', can_release: true }
  assert.equal(checkReleasePreview('p', plan), plan)
  for (const change of [{ project_id: 'q' }, { source_key: '' }, { head_sha: 'bad' }, { history: null },
    { history: [{ ...saved, project_id: 'q' }] }, { history: [{ ...saved, draft: 'false' }] },
    { history: [{ ...saved, push: false }] }]) {
    assert.throws(() => checkReleasePreview('p', { ...plan, ...change }), ReleaseSnapshotError)
  }
})

/** 无参数和返回值。成功必须完成本次确认的全部步骤，失败允许保留已核实的部分结果，链接只能来自平台步骤。 */
test('执行回执按本机、推送和平台目标核对完成范围', () => {
  const input = { request_id: 'current', version: 'v1.0.0', sha: 'a'.repeat(40), target: 'b'.repeat(64), push: true, create_release: true }
  const result = { project_id: 'p', request_id: input.request_id, target: input.target, sha: input.sha, tag: input.version,
    plan_id: 'e'.repeat(64), ok: true, steps: ['本机', '推送', '平台'] }
  checkReleaseExecution('p', input, { ...result, release_url: 'https://example.org/release' })
  checkReleaseExecution('p', input, { ...result, ok: false, error: '平台待核实', steps: ['本机', '推送'] })
  const local = { ...input, push: false, create_release: false }
  checkReleaseExecution('p', local, { ...result, steps: ['本机'] })
  assert.throws(() => checkReleaseExecution('p', local, result))
  for (const change of [{ request_id: 'previous' }, { steps: [] }, { steps: ['本机', '推送'] },
    { steps: ['本机', '推送', ' '] }, { ok: 'true' }, { ok: false }, { error: '失败' },
    { release_url: 'javascript:void(0)' }, { release_url: 'https://user@example.org/' }]) {
    assert.throws(() => checkReleaseExecution('p', input, { ...result, ...change }))
  }
})

/** 无参数和返回值。计划删除允许回到空列表，跨项目、重复计划或其他计划携带正文均须中断读取。 */
test('版本计划快照必须对应项目及所选正文', () => {
  const id = 'f'.repeat(64)
  const plan = { project_id: 'p', target: 'a'.repeat(64), sha: 'b'.repeat(40), version: 'v1.2.3', notes: '说明',
    push: false, create_release: false, draft: false, prerelease: false }
  const row = { id, plan, state: 'planned', local: false, remote: false }
  const data = { project_id: 'p', selected: id, entries: [row], unreadable: 0 }
  const empty = { project_id: 'p', entries: [], unreadable: 0 }
  assert.equal(checkReleaseCenter('p', id, empty), empty)
  assert.equal(checkReleaseCenter('p', id, data), data)
  for (const invalid of [
    { ...empty, project_id: 'q' }, { ...data, selected: '' }, { ...empty, selected: id }, { ...empty, unreadable: -1 },
    { ...data, entries: [row, row] }, { ...data, entries: [row, { ...row, id: 'd'.repeat(64) }] },
    ...[{ project_id: 'q' }, { sha: 'abc' }, { sha: [plan.sha] }, { target: '' }, { target: [plan.target] },
      { push: 'false' }, { create_release: true }, { draft: true }].map(change => ({ ...data, entries: [{ ...row, plan: { ...plan, ...change } }] })),
  ]) assert.throws(() => checkReleaseCenter('p', id, invalid), ReleaseSnapshotError)
})

/** 无参数与返回值。计划、标签和平台进度必须对应，缺少旧核实时间仍允许展示，错报正式发布或接受伪布尔值即失败。 */
test('发布中心仅展示证据一致的回执', () => {
  const id = 'e'.repeat(64)
  const plan = { project_id: 'p', target: 'a'.repeat(64), sha: 'b'.repeat(40), version: 'v1.2.3', notes: '',
    push: true, create_release: true, draft: true, prerelease: true }
  const row = { id, plan, state: 'draft', local: true, remote: true, platform: 'done' }
  /** 接收 change（回执局部替换对象），返回已核实快照，证据矛盾时抛出协议错误。 */
  function read(change) {
    return checkReleaseCenter('p', id, { project_id: 'p', selected: id, entries: [{ ...row, ...change }], unreadable: 0 })
  }
  for (const valid of [{}, { state: 'pending', platform: 'pending' }, { state: 'remote', platform: undefined },
    { state: 'local', remote: false, platform: undefined }, { state: 'unknown', local: false, remote: false, platform: undefined },
    { state: 'prerelease', plan: { ...plan, draft: false } }, { state: 'published', plan: { ...plan, draft: false, prerelease: false } }]) {
    assert.doesNotThrow(() => read(valid))
  }
  for (const bad of [{ state: 'published' }, { platform: 'pending' }, { local: false }, { remote: false }, { local: 'true' },
    { state: 'unknown' }, { state: 'local', remote: false }, { state: 'planned', local: false, remote: false, platform: undefined, verified_at: '旧回执' }]) {
    assert.throws(() => read(bad), ReleaseSnapshotError)
  }
})

/** 无参数、无返回值。缺失目标、同名版本被替换或平台无法保留选项仍可续办时断言失败。 */
test('续办需匹配完整计划，不能静默退回默认版本或正式发布', () => {
  const plan = { version: 'v1.0.0-beta.1', target: 'a'.repeat(64), sha: 'b'.repeat(40), notes: '说明',
    push: true, create_release: true, draft: true, prerelease: true }
  const current = { target: plan.target, history: [{ ...plan }], provider: 'github' }
  assert.equal(resumeProblem(plan, current), '')
  assert.equal(releaseGoal(plan), '预发布草稿')
  for (const changed of [{ target: '' }, { target: 'c'.repeat(64) }, { provider: 'gitlab' }, { history: [] }]) {
    assert.ok(resumeProblem(plan, { ...current, ...changed }))
  }
  for (const changed of [{ sha: 'd'.repeat(40) }, { notes: '已改' }, { draft: false }, { prerelease: false }]) {
    assert.ok(resumeProblem({ ...plan, ...changed }, current))
  }
})

/** 无参数、无返回值。错误接受预发布前导零、丢失构建信息或长编号舍入时断言失败。 */
test('版本草稿区分预发布编号与构建元数据', () => {
  assert.equal(nextPrerelease('v2.1.0+build-01'), 'v2.1.0-rc.1+build-01')
  assert.equal(nextPrerelease('2.1.0-beta'), '2.1.0-beta.1')
  assert.equal(nextPrerelease('v1.0.0-alpha.99999999999999999'), 'v1.0.0-alpha.100000000000000000')
  assert.equal(validReleaseVersion('1.0.0-beta.0+001'), true)
  for (const value of ['1.0.0-beta.01', '1.0.0-rc.lock', '01.0.0', 'v1.0.0-' + 'x'.repeat(240)]) {
    assert.equal(validReleaseVersion(value), false)
    assert.equal(nextPrerelease(value), '')
  }
})
