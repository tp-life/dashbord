/** 用内存中的窗口快照检查本轮来源，不调用模型、仓库或其他业务模块。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { matchesBrief, matchesStop, matchesSession, matchesSelection, matchesAnswer } from '../src/assistantSession.ts'

const session = { project_id: 'p', task_id: 't', revision: '1'.repeat(64) }
const at = '2026-12-31T00:00:00.123456789Z'
const commit = 'a'.repeat(40)
const input = {
  session, task_id: 't', project: true, task: false, note: false, commits: [{ id: commit, at }],
  code: { mode: 'diff', commit, file: 'key' }, readme: { from: 1, to: 3 }, pages: [{ id: 'page', at }],
}
const sources = [
  { kind: 'project', id: 'p' }, { kind: 'commit', id: commit },
  { kind: 'diff', id: commit, file: 'src/view.ts', file_key: 'key' },
  { kind: 'readme', id: 'b'.repeat(64) }, { kind: 'note', id: 'page' },
].map(item => ({ ...item, updated_at: at, text: '摘要' }))
const preview = { session, sources }
const answer = { ...preview, answered_at: at, inference: '推断', gaps: '', suggestion: '' }

/** 无参，无返回值。任务入口不能接收项目级、其他任务或缺少版本的旧响应，否则断言失败。 */
test('窗口按项目、任务和候选版本隔离', () => {
  assert.equal(matchesSession(session, 'p', 't'), true)
  assert.equal(matchesSession(session, 'p'), false)
  assert.equal(matchesSession(session, 'other', 't'), false)
  assert.equal(matchesSession(undefined, 'p', 't'), false)
  assert.equal(matchesSession({ ...session, revision: '' }, 'p', 't'), false)
  assert.equal(matchesSelection(input, undefined), false)
  assert.equal(matchesSelection(input, { ...preview, session: { ...session, task_id: 'other' } }), false)
  assert.equal(matchesSelection(input, { ...preview, session: { ...session, revision: '2'.repeat(64) } }), false)
})

/** 无参，无返回值。遗漏、插入未勾选任务、乱序、调换文件和同一毫秒内的资料改版都应拒绝。 */
test('按勾选顺序和原始版本核对预览', () => {
  assert.equal(matchesSelection(input, preview), true)
  for (const changed of [
    sources.slice(1), [sources[0], { ...sources[0], kind: 'task', id: 't' }, ...sources.slice(1)],
    [...sources].reverse(), sources.with(2, { ...sources[2], file_key: 'other' }),
    sources.with(3, { ...sources[3], id: 'HEAD' }), sources.with(4, { ...sources[4], updated_at: at.replace('789', '788') }),
  ]) assert.equal(matchesSelection(input, { session, sources: changed }), false)
})

/** 无参，无返回值。主笔记由预览首次确定身份，回答回传的正文和定位目标有任何变化均不能展示。 */
test('只允许在已预览的资料内定位回答', () => {
  assert.equal(matchesAnswer(preview, answer), true)
  assert.equal(matchesAnswer(preview, { ...answer, session: { ...session, revision: '0'.repeat(64) } }), false)
  assert.equal(matchesAnswer(preview, { ...answer, sources: sources.with(2, { ...sources[2], file: 'other' }) }), false)
  const note = { session, sources: [sources[4]] }
  assert.equal(matchesSelection({ session, task_id: 't', note: true, pages: [], commits: [] }, note), true)
  for (const patch of [{ id: 'other' }, { text: '不同正文' }, { kind: 'task' }]) {
    assert.equal(matchesAnswer(note, { ...answer, sources: [{ ...sources[4], ...patch }] }), false)
  }
})

/** 无参数或返回值。相同仓库和模板下错任务、换账号或另一项目停止回执被采纳时失败。 */
test('简报和停止回执只属于原窗口选择', () => {
  const scope = { session, template: 'fix', template_id: 'one', instructions: true, level: 'L2', tree_version: 'tree', targets: 'docs' }
  const doc = { ...scope, body: '交接正文' }
  assert.ok(matchesBrief(doc, scope))
  for (const patch of [{ session: { ...session, task_id: 'other' } }, { session: { ...session, revision: '2'.repeat(64) } },
    { template_id: 'two' }, { template: 'feature' }, { targets: '' }, { instructions: false }, { level: 'L1' }, { body: ' ' }]) {
    assert.equal(matchesBrief({ ...doc, ...patch }, scope), false)
  }
  assert.ok(matchesStop({ project_id: 'p', revoked: true }, 'p'))
  for (const receipt of [null, { revoked: true }, { project_id: 'other', revoked: true }, { project_id: 'p', revoked: 1 }]) {
    assert.equal(matchesStop(receipt, 'p'), false)
  }
})
