/** 作业阅读器用例只使用本地合成文本，不请求平台或模型。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { ciLogLines, ciLogMatches, ciLogWindow, ciLogSelectionError } from '../src/ciLog.ts'

/** 无参数、无返回值。时间前缀、空行、末尾换行或隐藏行造成行号偏移时断言失败。 */
test('脱敏行号与连续选段共用同一坐标', () => {
  assert.deepEqual(ciLogLines(''), [])
  const rows = ciLogLines('2026-12-30T12:00:00.5Z ##[warning]failed retry\n\n[已隐去]\n错误\n')
  assert.equal(rows.length, 4)
  assert.equal(rows[0].stamp, '2026-12-30T12:00:00.5Z ')
  assert.equal(rows[1].text, '')
  assert.deepEqual(ciLogMatches(rows, 'warning', 'FAILED'), [1])
  assert.deepEqual(ciLogMatches(rows, 'error', ''), [4])
  assert.ok(ciLogSelectionError(rows, { from: 2, to: 3 }))
  assert.equal(ciLogSelectionError(rows, { from: 2, to: 4 }), '')
  assert.ok(ciLogSelectionError(rows, { from: 1, to: 5 }))
})

/** 无参数、无返回值。跨段命中遗漏、正则字符被执行或上下文切断时断言失败。 */
test('正文检索覆盖整个快照并保留相邻原行', () => {
  const rows = ciLogLines('开始\n'.repeat(99) + '##[error] Build [x]\n' + '后续\n'.repeat(121) + 'FATAL Build [x]')
  assert.deepEqual(ciLogMatches(rows, 'error', 'build [X]'), [100, 222])
  assert.deepEqual(ciLogMatches(rows, 'all', '.*'), [])
  assert.deepEqual(ciLogWindow(rows.length, 1), { from: 1, to: 100 })
  assert.deepEqual(ciLogWindow(rows.length, 100), { from: 50, to: 149 })
  assert.deepEqual(ciLogWindow(rows.length, 222), { from: 123, to: 222 })
  assert.deepEqual(ciLogWindow(0, 0), { from: 0, to: 0 })
  assert.equal(ciLogSelectionError(rows, { from: 100, to: 219 }), '')
  assert.ok(ciLogSelectionError(rows, { from: 100, to: 220 }))
})

/** 无参数、无返回值。隐藏时间列后仍应按原始字节预算提示，漏算换行或多字节字符时断言失败。 */
test('选段按完整编码字节限制长度', () => {
  const rows = ciLogLines(('字'.repeat(1000) + '\n').repeat(4))
  assert.ok(ciLogSelectionError(rows, { from: 1, to: 4 }))
  assert.equal(ciLogSelectionError(rows, { from: 1, to: 3 }), '')
})
