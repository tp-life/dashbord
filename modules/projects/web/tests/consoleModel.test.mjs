/** 本机控制台纯展示用例，不启动任务或依赖浏览器。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { appendLog, consoleLines, consoleLocation, emptyLog, inConsolePage, logTail } from '../src/consoleModel.ts'

/** 无参数和返回值。拒绝半行、错误的字节边界和非安全整数，裁剪时必须完整保留下一行。 */
test('增量日志按字节核对位置，浏览窗口按完整行裁剪', () => {
  const part = { output: '中\n', next: 4, truncated: false, run: { status: 'running' } }
  for (const invalid of [{ next: 2 }, { next: 5 }, { output: 'abcd' }, { next: 2 ** 53, truncated: true },
    { truncated: 'false' }, { output: undefined, next: 0 }, { run: { status: 'unknown' } }]) {
    assert.throws(() => appendLog(emptyLog(), { ...part, ...invalid }), /日志位置/)
  }
  const old = { ...emptyLog(), text: 'x\n'.repeat(200000), offset: 400000 }
  const result = appendLog(old, { ...part, next: 400004 })
  assert.equal(result.text, old.text.slice(2) + part.output)
  assert.equal(result.truncated, true)
})

/** 无参数和返回值。两个窗口分别按完整行裁剪，模拟落点恰好是代理对中间或在上一行末尾。切断字符或游标倒退即失败。 */
test('本地检查不展示半行，过期截断通知不覆盖已有位置', () => {
  const last = '末'.repeat(4997) + '\n'
  assert.equal(logTail('旧行🙂\n' + last, 5000), last)
  assert.equal(logTail('旧行\n' + last, last.length), last)
  const old = appendLog(emptyLog(), { output: '中🙂\n', next: 8, truncated: false, run: { status: 'running' } })
  const response = { truncated: true, output: '末\n', run: { status: 'success' } }
  for (const next of [4, 8, 12]) assert.throws(() => appendLog(old, { ...response, next }), /日志位置/)
  assert.equal(appendLog(old, { ...response, next: 13 }).text, '末\n')
})

/** 无参数与返回值，中文字符游标误算、重连拼接重复或覆盖暂停状态时失败。 */
test('切换后按服务端位置接续，截断替换旧片段', () => {
  const a = appendLog({ ...emptyLog(), search: '错', paused: true }, { output: '错\n', next: 4, truncated: false, run: { status: 'running' } })
  const b = appendLog(emptyLog(), { output: 'B\n', next: 2, truncated: false, run: { status: 'success' } })
  assert.equal(a.offset, 4)
  assert.equal(b.text, 'B\n')
  const tail = appendLog(a, { output: '末尾\n', next: 100, truncated: true, run: { status: 'error' } })
  assert.deepEqual([tail.text, tail.paused, tail.search, tail.finished], ['末尾\n', true, '错', true])
})

/** 无参数与返回值，搜索误用正则、筛选页面错误或接受危险路径时断言失败。 */
test('问题过滤与本机位置只保留可核对的相对路径', () => {
  const result = consoleLines('正常\nsrc/入口.ts(12,2): Error [X]\n', '[x]', true)
  assert.equal(result.count, 1)
  assert.equal(result.locations[0].line, 12)
  assert.equal(consoleLocation('/tmp/demo.go:12: failure'), undefined)
  assert.equal(consoleLocation('../demo.go:12: failure'), undefined)
  assert.ok(inConsolePage({ name: '服务', command: 'go test ./...' }, '测试'))
  assert.ok(inConsolePage({ name: '打包', command: 'npm run build' }, '构建'))
})
