/** 风险投影与本机通知生命周期。只使用项目模块定义的公开统计形状，禁止借用其他模块的运行对象。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { projectSummary } from '../src/projectPages.ts'
import { projectRisks, pruneReminders, readReminders, retainReminders, riskDetail, setReminder, updateReminderStorage } from '../src/projectRisks.ts'

const now = Date.parse('2026-12-30T05:00:00Z')
const project = { id: 'a', name: 'private', local_dir: '/private', github_repo: 'private/repo' }
const task = { kind: 'task', project_id: 'a', target: 't', title: 'private', count: 1, number: 5,
  due_at: '2026-12-29T00:00:00+08:00', all_day: true, changed_at: '2026-12-28T00:00:00Z' }
const input = { projects: [project], now, received: now, ready: false, stale: false,
  report: { items: [task, task], unverified_ci: [] } }

/** 无参数与返回值。重复采样、导航目标、证据变化、过期或解除不符合规则时断言失败。 */
test('任务按证据延后，失联保留，更新或解除后不再抑制', () => {
  const { items } = projectRisks(input)
  assert.equal(items.length, 1)
  assert.equal(items[0].ref, 'task:t')
  assert.match(items[0].evidence, /2026-12-29/)
  const saved = setReminder([], items[0], now, true)
  assert.doesNotMatch(JSON.stringify(saved), /private/)
  assert.deepEqual(readReminders(JSON.stringify(saved), now + 3600_000), [])
  assert.deepEqual(readReminders('bad json', now), [])
  const offline = projectRisks({ ...input, failed: true })
  assert.ok(offline.items[0].uncertain)
  assert.deepEqual(retainReminders(saved, offline.items, offline.complete, now), saved)
  for (const evidence of [[], [{ ...task, count: 2 }]]) {
    const next = projectRisks({ ...input, report: { items: evidence, unverified_ci: ['b'] } })
    assert.deepEqual(retainReminders(saved, next.items, next.complete, now), [])
  }
  assert.deepEqual(setReminder(saved, items[0], now, false), [])
})

/** 无参数与返回值。归档、暂停、未就绪、采样时间变化与状态恢复必须独立处理，混淆时断言失败。 */
test('归档和暂停保留部署提醒，未就绪不能确认解除', () => {
  const stats = new Map([['a', { total: 3, running: 1, bad: 2 }]])
  const base = { ...input, projects: [{ ...project, archived: true, stage: 'paused:development' }], stats, ready: true }
  const { items } = projectRisks(base)
  assert.equal(items.length, 1)
  assert.equal(items[0].ref, 'tab:deploy')
  const saved = setReminder([], items[0], now, true)
  assert.equal(projectRisks({ ...base, received: now + 1 }).items[0].stamp, items[0].stamp)
  const unknown = projectRisks({ ...base, ready: false })
  assert.deepEqual(retainReminders(saved, unknown.items, unknown.complete, now), saved)
  const resolved = projectRisks({ ...base, stats: new Map() })
  assert.deepEqual(retainReminders(saved, resolved.items, resolved.complete, now), [])
})

/** 无参数及返回值。计划重新轮询时仓库和部署可能没有刷新，旧页不能误清或覆盖别的窗口刚延后的新证据。 */
test('部署与仓库延后按各自收到快照的时间独立清理', () => {
  const git = { is_repo: true, conflicted: 1, changed: 1, untracked: 0, checked_at: new Date(now).toISOString() }
  const stats = new Map([['a', { total: 3, running: 1, bad: 2 }]])
  const base = { ...input, projects: [{ ...project, git }], stats, ready: true, report: null }
  const current = projectRisks(base)
  const records = current.items.map(item => setReminder([], item, now + 15, true)[0])
  assert.equal(records.length, 2)
  const old = { plan: now + 60, ci: now + 60, git: now, deploy: now }
  assert.deepEqual(retainReminders(records, [], current.complete, now + 80, old), records)
  for (const item of current.items) {
    assert.equal(setReminder(records, { ...item, stamp: 'older' }, now + 80, true, old[item.source]), records)
  }
  const remaining = retainReminders(records, [], current.complete, now + 80, { ...old, deploy: now + 70 })
  assert.deepEqual(remaining.map(item => item.source), ['git'])
})

/** 无参数与返回值。零时间、冲突优先级及项目之间的来源隔离错误时断言失败。 */
test('长期改动不读取零时间，其他仓库未检查不影响本仓库解除', () => {
  const git = { is_repo: true, changed: 3, untracked: 0, checked_at: new Date(now).toISOString(), dirty_since: '0001-01-01T00:00:00Z' }
  const base = { ...input, projects: [{ ...project, git }, { ...project, id: 'b' }], report: null }
  assert.equal(projectRisks(base).items.length, 0)
  git.dirty_since = new Date(now - 72 * 3600_000).toISOString()
  assert.equal(projectRisks(base).items[0].label, '长期未提交')
  git.conflicted = 1
  const { items } = projectRisks(base)
  assert.equal(items.length, 1)
  assert.equal(items[0].label, '合并冲突')
  const saved = setReminder([], items[0], now, true)
  git.conflicted = git.changed = 0
  const clean = projectRisks(base)
  assert.equal(clean.pendingGit, 1)
  assert.deepEqual(retainReminders(saved, clean.items, clean.complete, now), [])
})

/** 无参数或返回值。通过实际目录投影核对首次发现时刻、分支隔离和通知隐私，任一偏差均断言失败。 */
test('目录保留 72 小时边界，同一提交换分支不继承旧延后', () => {
  const since = now - 72 * 3600_000
  const original = { is_repo: true, changed: 1, untracked: 0, checked_at: new Date(now).toISOString(),
    dirty_since: new Date(since).toISOString(), head_sha: 'c'.repeat(40), branch: 'private-original', risk_binding: 'a'.repeat(64) }
  /** 接收 patch（Git 样本覆盖字段），返回经过目录与提醒两次投影的风险。样本缺失由调用方断言。 */
  function read(patch) {
    const summary = projectSummary({ ...project, git: { ...original, ...patch } })
    return projectRisks({ ...input, projects: [summary], report: null })
  }
  assert.equal(read({ dirty_since: new Date(since + 1).toISOString() }).items.length, 0)
  for (const conflicted of [0, 1]) {
    const [before] = read({ conflicted }).items
    assert.equal(before.label, conflicted ? '合并冲突' : '长期未提交')
    const saved = setReminder([], before, now, true)
    const refreshed = read({ conflicted, checked_at: new Date(now + 100).toISOString() })
    assert.deepEqual(retainReminders(saved, refreshed.items, refreshed.complete, now + 100), saved)
    const moved = read({ conflicted, branch: 'private-next', risk_binding: 'b'.repeat(64) })
    assert.equal(moved.items[0].key, before.key)
    assert.notEqual(moved.items[0].stamp, before.stamp)
    assert.deepEqual(retainReminders(saved, moved.items, moved.complete, now + 200), [])
    const newer = setReminder([], moved.items[0], now + 300, true)
    assert.equal(setReminder(newer, before, now + 400, false, now, saved[0]), newer)
    // 旧宿主与无效摘要不能使原始分支名退回到浏览器持久化记录中。
    const legacy = read({ conflicted, risk_binding: undefined }).items[0]
    const bad = read({ conflicted, risk_binding: 'private-next' }).items[0]
    assert.equal(bad.stamp, legacy.stamp)
    assert.doesNotMatch(JSON.stringify([...saved, ...newer, ...setReminder([], bad, now, true)]), /private/)
  }
})

/** 无参数与返回值。前置变化不一定更新后继版本，提醒必须重新出现，待核实的明细不能披露前置数。 */
test('风险明细只导航当前对象，前置交付后旧提醒失效', () => {
  const override = { ...task, kind: 'override', count: 3, pending: 2, due_at: undefined }
  const summary = projectRisks({ ...input, report: { items: [override], unverified_ci: [] } })
  assert.deepEqual(summary.items[0].group, { kind: 'override', count: 3 })
  assert.equal(riskDetail(override).ref, 'task:t')
  assert.match(riskDetail(override).detail, /2 项前置未交付/)
  const saved = setReminder([], summary.items[0], now, true)
  assert.doesNotMatch(JSON.stringify(saved), /private/)
  const updated = projectRisks({ ...input, report: { items: [{ ...override, pending: 1 }], unverified_ci: [] } })
  assert.deepEqual(retainReminders(saved, updated.items, updated.complete, now), [])
  const unknown = { ...override, kind: 'unresolved', unverified: true }
  assert.doesNotMatch(riskDetail(unknown).detail, /项前置未交付/)
  assert.equal(projectRisks({ ...input, report: { items: [unknown], unverified_ci: [] } }).items[0].uncertain, true)
  assert.equal(riskDetail({ ...task, kind: 'milestone', number: 0 }).ref, 'milestone:t')
  assert.equal(projectRisks(input).items[0].group, undefined)
})

/** 无参数与返回值。首项和总数相同时整组版本仍能唤醒提醒；旧页面与来源失联不能覆盖新延后。 */
test('整组证据变化与多标签页续期分别核对', () => {
  const old = { ...task, count: 9, revision: 'a'.repeat(64) }
  const current = { ...old, revision: 'b'.repeat(64) }
  const a = projectRisks({ ...input, report: { items: [old], unverified_ci: [] } })
  const b = projectRisks({ ...input, report: { items: [current], unverified_ci: [] } })
  const saved = setReminder([], a.items[0], now, true)
  assert.equal(b.items[0].group.revision, current.revision)
  assert.notEqual(a.items[0].stamp, b.items[0].stamp)
  assert.deepEqual(retainReminders(saved, b.items, b.complete, now + 100, now + 1), [])
  const newer = setReminder([], b.items[0], now + 50, true)
  assert.deepEqual(retainReminders(newer, a.items, a.complete, now + 100, now + 20), newer)
  assert.deepEqual(setReminder(newer, a.items[0], now + 100, false), newer)
  assert.deepEqual(pruneReminders(newer, saved, []), newer)
  const renewed = setReminder([], a.items[0], now + 50, true)
  assert.deepEqual(pruneReminders(renewed, saved, []), renewed)
  assert.deepEqual(pruneReminders(saved, saved, []), [])
  const unknown = projectRisks({ ...input, failed: true })
  assert.deepEqual(retainReminders(newer, unknown.items, unknown.complete, now + 100, now + 80), newer)
  assert.deepEqual(readReminders(JSON.stringify(saved), now + 3600_000, true), saved)
})

/** 无参数，返回本机写入生命周期的断言 Promise。页面退出、身份缺失或写入异常时均不得重放。 */
test('本机提醒写入尊重页面退出，并且回调异常不触发二次更新', async () => {
  const controller = new AbortController()
  let writes = 0
  await updateReminderStorage('', controller.signal, () => { writes++ })
  await updateReminderStorage('projects.risks.example', controller.signal, () => { writes++ })
  assert.equal(writes, 1)
  await assert.rejects(updateReminderStorage('projects.risks.example', controller.signal, () => {
    writes++
    throw new Error('write failed')
  }), /write failed/)
  controller.abort()
  await updateReminderStorage('projects.risks.example', controller.signal, () => { writes++ })
  assert.equal(writes, 2)
})

/** 无参数与返回值。非首项重跑、跨标签清理、过期后展开或错误导航导致不一致时断言失败。 */
test('连续失败按工作流与整组版本延后，失效来源不能清除新提醒', () => {
  const run = { kind: 'ci', project_id: project.id, workflow: '8', number: 50, target: '900', count: 2,
    revision: 'a'.repeat(64), changed_at: task.changed_at }
  const next = { ...run, revision: 'b'.repeat(64) }
  const before = projectRisks({ ...input, report: { items: [run], unverified_ci: [] } })
  const after = projectRisks({ ...input, report: { items: [next], unverified_ci: [] } })
  assert.deepEqual(after.items[0].group, { kind: 'ci', count: 2, workflow: '8', revision: next.revision })
  const saved = setReminder([], before.items[0], now, true)
  assert.deepEqual(retainReminders(saved, after.items, after.complete, now + 100, now + 1), [])
  const newer = setReminder([], after.items[0], now + 50, true)
  assert.deepEqual(retainReminders(newer, before.items, before.complete, now + 100, now + 10), newer)
  assert.equal(setReminder(newer, before.items[0], now + 100, true, now + 10), newer)
  assert.equal(setReminder(newer, before.items[0], now + 100, false, now + 10), newer)
  assert.equal(setReminder(newer, before.items[0], now + 100, true, now + 70)[0].stamp, before.items[0].stamp)
  const stale = projectRisks({ ...input, report: { items: [{ ...run, unverified: true }], unverified_ci: ['a'] } })
  assert.equal(stale.items[0].group, undefined)
  assert.deepEqual(retainReminders(newer, stale.items, stale.complete, now + 100, now + 75), newer)
  const resolved = projectRisks({ ...input, report: { items: [], unverified_ci: [] } })
  assert.deepEqual(retainReminders(newer, [], resolved.complete, now + 100, now + 75), [])
  const row = riskDetail({ ...run, target: '893', number: 49, attempt: 3, conclusion: 'timed_out' })
  assert.equal(row.ref, 'run:893')
  assert.equal(row.title, '运行 #49 · 第 3 次尝试 · 超时')
  assert.equal(riskDetail({ ...run, conclusion: 'startup_failure' }).title, '运行 #50 · 启动失败')
  assert.equal(JSON.stringify(newer).includes('private'), false)
})

/** 无参数或返回值。同一证据跨窗口续期后，旧页不能清掉新提醒，正在查看新期限的页面应能立即恢复。 */
test('恢复提醒只解除当前看到的延后期限', () => {
  const [risk] = projectRisks(input).items
  const old = setReminder([], risk, now, true)
  const renewed = setReminder(old, risk, now + 20, true)
  assert.equal(setReminder(renewed, risk, now + 30, false, now, old[0]), renewed)
  assert.deepEqual(setReminder(renewed, risk, now + 30, false, now, renewed[0]), [])
})
