/** 助手回答只解析本轮数字序号，模拟输入无需网络、模型和其他业务模块。 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { citationLines } from '../src/assistantCitations.ts'

/** 无参数或返回值。每行独立去重，乱序、重复和不存在的资料不能串到其他行或其他轮。 */
test('引用只在当前轮可见范围内定位', () => {
  const text = '依据[资料2][资料1][资料2]\n没有引用\n另一个条件[资料3]'
  const lines = citationLines(text, 2)
  assert.deepEqual(lines.map(line => line.numbers), [[2, 1], [], []])
  assert.deepEqual(lines.map(line => line.invalid), [false, false, true])
  assert.equal(lines.map(line => line.text).join('\n'), text)
  assert.deepEqual(citationLines(text, 1)[0].numbers, [1])
  assert.deepEqual(citationLines(text, 0)[0].numbers, [])
})

/** 无参数或返回值。模型伪造地址、标识或非规范数字时保留原文，不能构造任何额外导航。 */
test('只接受规范十进制资料编号', () => {
  for (const value of ['0', '-1', '01', '1.0', '1e0', ' 1', '1,2', '9007199254740993', 'https://example.invalid', 'task:1', '']) {
    const text = '[资料' + value + ']'
    assert.deepEqual(citationLines(text, 3), [{ text, numbers: [], invalid: true, overflow: false }])
  }
})

/** 无参数或返回值。限制长回答的按钮数量，超过展示预算的尾部应保留可读原文。 */
test('大量换行只产生有限的定位区', () => {
  const text = '[资料1]\n'.repeat(1000)
  const lines = citationLines(text, 1)
  assert.equal(lines.length, 81)
  assert.equal(lines.at(-1).overflow, true)
  assert.deepEqual(lines.at(-1).numbers, [])
  assert.equal(lines.map(line => line.text).join('\n'), text)
})
