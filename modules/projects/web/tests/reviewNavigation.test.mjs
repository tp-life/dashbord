/** PR/MR 阅读器的纯数据用例。模拟文件及坐标，无平台账号、网络或跨模块测试依赖。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { adjacentReviewPoint, matchesProposalPreview, matchesReviewPreview, matchesReviewReceipt, reviewNavigation, reviewWindow, sameReviewLine } from '../src/reviewNavigation.ts'

const previous = {
  path: 'old.ts', old_path: 'old.ts', line: 2, page: 1, side: 'RIGHT',
  head: 'old-head', base: 'old-base', version: 'prior', context: 'same-context',
}

/** 接收 line（新行号）与 patch（可选覆盖字段），返回当前页的一条新增行，允许用错误字段模拟过期来源，无异常。 */
function addition(line, patch = {}) {
  return {
    kind: '+', new: line, text: '变化',
    anchor: { ...previous, line, path: 'new.ts', head: 'head', base: 'base', page: 2, version: 'v2', ...patch },
  }
}

/** 接收 lines（文件的原始显示行），返回含一个无法解析的文件及一个重命名文件的差异页，无异常。 */
function page(lines) {
  return { head: 'head', base: 'base', more: false, files: [
    { path: 'image.png', old_path: 'image.png' },
    { path: 'new.ts', old_path: 'old.ts', lines },
  ] }
}

/** 无参数和返回值。重复上下文只允许导航，不能据此承认原位置；跨分段和文件后仍使用原始行号。 */
test('重命名、候选重复、跨文件与跨段导航', () => {
  const lines = [addition(10)]
  for (let i = 1; i < reviewWindow; i++) lines.push({ kind: ' ', new: i + 10, old: i, text: '未改动' })
  lines.push(addition(10 + reviewWindow))
  const { points, rows, candidates } = reviewNavigation(page(lines), 2, previous)
  assert.equal(candidates.length, 2)
  assert.equal(rows[0].size, 0)
  assert.equal(rows[1].get(reviewWindow).anchor, lines.at(-1).anchor)
  assert.equal(sameReviewLine(previous, points[0].anchor), false)
  assert.equal(sameReviewLine({ ...points[0].anchor }, points[0].anchor), true)
  assert.equal(adjacentReviewPoint(points, { file: 0, row: -1 }, 1), points[0])
  assert.equal(adjacentReviewPoint(points, points[0], 1), points[1])
  assert.equal(adjacentReviewPoint(points, points[1], -1), points[0])
  assert.equal(adjacentReviewPoint(points, points[1], 1), undefined)
  assert.equal(adjacentReviewPoint(points, points[0], -1), undefined)
})

/** 无参数和返回值。路径、页码、侧别和原始行必须一致；同一坐标重复出现或文件名重复时禁用对应的定位入口。 */
test('排除错误版本、伪造坐标和重复目标', () => {
  const lines = [addition(1), addition(1), addition(2, { head: 'old' }), addition(3, { page: 1 }),
    addition(4, { side: 'LEFT' }), addition(5, { line: 50 }), addition(6, { base: 'moved' }),
    addition(7, { path: 'other' }), addition(8, { old_path: 'other' }), addition(9, { context: '' }),
    addition(10, { version: '' }), { ...addition(11), kind: ' ' }]
  assert.equal(reviewNavigation(page(lines), 2).points.length, 0)
  const duplicate = page([addition(12)])
  duplicate.files.push(duplicate.files[1])
  assert.equal(reviewNavigation(duplicate, 2).points.length, 0)
})

/** 无参数和返回值。删除侧与新增侧可共享行号，但不能共享评论位置，任意字段变更都要重新选行。 */
test('同号左右行与返回预览的坐标复核', () => {
  const right = addition(23)
  const left = { kind: '-', old: 23, text: '旧', anchor: { ...right.anchor, side: 'LEFT' } }
  const result = reviewNavigation(page([left, right]), 2, previous)
  assert.equal(result.points.length, 2)
  assert.equal(result.candidates.length, 1)
  assert.equal(result.candidates[0].anchor, right.anchor)
  for (const field of Object.keys(right.anchor)) {
    assert.equal(sameReviewLine(right.anchor, { ...right.anchor, [field]: 'changed' }), false, field)
  }
})

/** 无参数及返回值。相同提交改投另一分支、错位的检查摘要或邻行回执均不能成为用户可确认的预览。 */
test('评审预览必须核对原方向、检查对象和行内选择', () => {
  const subject = { source_key: 'repo', object_id: 'node', number: 8, head_sha: 'head', source_branch: 'dev', target_branch: 'main', title: '评审' }
  const policy = { head: 'head', base: 'base', target: 'main' }
  const plan = { ...subject, project_id: 'p', action: 'merge', ticket: 'once', login: 'user', repo: 'team/repo', base_sha: 'base', draft: false, policy, can_merge: true }
  const intent = { source_key: 'repo', object_id: 'node', action: 'merge', head_sha: 'head' }
  assert.ok(matchesReviewPreview('p', subject, intent, plan))
  for (const patch of [{ ticket: '' }, { project_id: 'q' }, { number: 9 }, { source_key: 'other' }, { object_id: 'other' }, { action: 'close' }, { target_branch: 'release' }, { draft: true }, { can_merge: false },
    { policy: undefined }, { policy: { ...policy, base: 'other' } }, { policy: { ...policy, head: 'other' } }]) {
    assert.equal(matchesReviewPreview('p', subject, intent, { ...plan, ...patch }), false)
  }
  const line = addition(4)
  const inline = { ...intent, action: 'inline', anchor: line.anchor }
  assert.ok(matchesReviewPreview('p', subject, inline, { ...plan, action: 'inline', line }))
  assert.equal(matchesReviewPreview('p', subject, inline, { ...plan, action: 'inline', line: addition(5) }), false)
})

/** 无参数或返回值。只有平台认可的草稿前缀可以改变原始标题，错位预览或迟到的另一张票据不允许清理草稿。 */
test('建单只确认同一来源和标题，远端结果需要原票据', () => {
  const proposal = { title: '修复', draft: true, source_branch: 'dev', target_branch: 'main' }
  const input = { proposal, action: 'create', source_key: 'repo' }
  const preview = { ...proposal, action: 'create', source_key: 'repo', title: 'Draft: 修复', project_id: 'p',
    number: 0, object_id: '', provider: 'gitlab', ticket: 'once', login: 'user', head_sha: 'head', base_sha: 'base' }
  assert.ok(matchesProposalPreview('p', input, preview))
  for (const patch of [{ title: '另一个标题' }, { provider: 'github' }, { source_key: 'other' }, { number: 1 },
    { project_id: 'other' }, { target_branch: 'release' }, { action: 'comment' }, { object_id: 'node' }]) {
    assert.equal(matchesProposalPreview('p', input, { ...preview, ...patch }), false)
  }
  const result = { outcome: 'done', ticket: 'once', message: '成功' }
  assert.ok(matchesReviewReceipt('once', result))
  for (const patch of [{ ticket: undefined }, { ticket: 'other' }, { message: '' }, { outcome: 'ok' }]) {
    assert.equal(matchesReviewReceipt('once', { ...result, ...patch }), false)
  }
})
