/** 报告窗口核对仅使用伪造范围和版本，不读取业务资料或浏览器账号。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { matchesReportWindow } from '../src/reportWindow.ts'

/** 无参数和返回值。空字段省略应兼容，替换项目、日期、版本或确认意图不能被识别为同一轮。 */
test('复读报告须与项目和时间选择相符', () => {
  const range = { kind: 'release', zone: 'UTC', day: '2026-12-30', end: '2026-12-31', plan: 'r', iteration: '' }
  const input = { ...range, base: '', verify_only: false, verify_risks: false }
  const page = { project_id: 'p', range, draft_scope: 'a'.repeat(64), tree_scope: 'b'.repeat(64), source_revision: 'c'.repeat(64) }
  assert.ok(matchesReportWindow(page, 'p', input))
  assert.ok(matchesReportWindow({ body: '旧版' }, 'p', input))
  for (const patch of [{ project_id: 'q' }, { draft_scope: undefined }, { tree_scope: '' }, { range: null }]) {
    assert.equal(matchesReportWindow({ ...page, ...patch }, 'p', input), false)
  }
  for (const patch of [{ plan: 'other' }, { zone: 'Asia/Shanghai' }, { end: range.day }, { verify_only: true }, { base: null }]) {
    assert.equal(matchesReportWindow({ ...page, range: { ...range, ...patch } }, 'p', input), false)
  }
})
