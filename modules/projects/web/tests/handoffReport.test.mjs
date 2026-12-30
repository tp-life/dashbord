/** 使用内存文件和本机核对回执样本验证手工交接。无需网络、外部代理或真实仓库。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { fitsReport, matchesHandoffReview, readReportFile } from '../src/handoffReport.ts'

const scope = { level: 'L2', task: 't1', base: 'a'.repeat(40), treeVersion: '1'.repeat(64), directories: ['src'] }
const head = 'b'.repeat(40)
const report = {
  version: 1, task_id: scope.task, base_sha: scope.base, summary: '已调整提示',
  files: ['src/app.ts', 'src-old/missing.ts'], commits: [head], tests: ['未运行'], pending: [], risks: null,
}
const raw = JSON.stringify(report)
const view = {
  level: scope.level, tree_version: scope.treeVersion, revision: '2'.repeat(64), report, head, directories: scope.directories,
  commits: [head, 'c'.repeat(40)], files: ['src/app.ts', 'readme.md'], hidden: true,
  unmatched: ['src-old/missing.ts'], outside_claims: ['src-old/missing.ts'],
  changes: [
    { path: 'src/app.ts', kind: 'M', reported: true, readable: true },
    { path: 'readme.md', kind: 'A', reported: false, readable: false, outside: true },
  ],
}

/** 无参数，返回 Promise<void>。重复键被折叠、多字节预算错误或损坏文件可读时断言失败。 */
test('本地文件保留重复字段供服务端检查，并按 UTF-8 字节计算上限', async () => {
  const repeated = '{"summary":"甲","summary":"乙"}'
  assert.equal(await readReportFile(new Blob([repeated])), repeated)
  assert.equal(fitsReport('好'.repeat(21333) + 'a'), true)
  assert.equal(fitsReport('好'.repeat(21334)), false)
  for (const data of ['', '[]', '{broken', new Uint8Array([123, 255, 125]), '{' + ' '.repeat(64000)]) {
    await assert.rejects(readReportFile(new Blob([data])))
  }
})

/** 无参数、无返回值。正常前进应可核对，回执改变声明、工作树或本机证据时不得允许勾选，否则断言失败。 */
test('回执须与代理原文、目标目录、工作树和本机提交逐项对应', () => {
  assert.ok(matchesHandoffReview(view, raw, scope))
  for (const patch of [
    { level: 'L1' }, { tree_version: '3'.repeat(64) }, { revision: '' }, { directories: ['src-old'] }, { commits: [] },
    { report: { ...report, tests: ['通过'] } }, { report: { ...report, summary: '其他任务' } },
    { commits: [head, head] }, { commits: [scope.base, head] }, { head: scope.base }, { unmatched: [] },
    { outside_claims: [] }, { files: [] }, { changes: [{ ...view.changes[0], reported: false }, view.changes[1]] },
    { changes: [view.changes[0], { ...view.changes[1], outside: false }] },
  ]) assert.equal(matchesHandoffReview({ ...view, ...patch }, raw, scope), false)
  assert.equal(matchesHandoffReview(view, raw, { ...scope, task: 't2' }), false)
  assert.equal(matchesHandoffReview(view, '{', scope), false)
})

/** 无参数、无返回值。只读审阅允许空范围和缺省数组，漏发核对清单时必须拒绝，否则断言失败。 */
test('同一起点的只读回报区分空清单与缺失的本机证据', () => {
  const original = { version: 1, task_id: scope.task, base_sha: scope.base, summary: '无需修改' }
  const readonly = { ...scope, level: 'L1' }
  const empty = { ...view, level: 'L1', report: { ...original, files: null, commits: null }, head: scope.base,
    commits: [], files: [], changes: [], unmatched: [], outside_claims: [] }
  assert.ok(matchesHandoffReview(empty, JSON.stringify(original), readonly))
  assert.equal(matchesHandoffReview({ ...empty, commits: null }, JSON.stringify(original), readonly), false)
})
