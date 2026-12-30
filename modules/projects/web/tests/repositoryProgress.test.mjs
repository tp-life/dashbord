/** 仓库检查流的浏览器无关样本，不访问网络或宿主状态。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { checkPriority, emptyProgress, readProgress } from '../src/repositoryProgress.ts'

/** 无参数和返回值，当前项目被重复入队或顺序被可见行覆盖时失败。 */
test('当前项目优先，重复挂载的行只出现一次', () => {
  assert.deepEqual(checkPriority('a', ['b', 'a', 'b', 'c']), ['a', 'b', 'c'])
  assert.equal(checkPriority(undefined, Array.from({ length: 200 }, (_, i) => String(i))).length, 128)
})

/** 无参数和返回值，断流、重复回执或乱序时间覆盖最新结果时失败。 */
test('逐仓终态去重，必须收齐结果和完成帧', () => {
  const p = emptyProgress()
  readProgress(p, '{"total":3}')
  const first = '{"id":"a","state":"ok","checked_at":"2026-12-30T10:00:00Z"}'
  readProgress(p, first)
  assert.throws(() => readProgress(p, first))
  assert.throws(() => readProgress(p, '{"complete":true}'))
  readProgress(p, '{"id":"c","state":"stale"}')
  readProgress(p, '{"id":"b","state":"failed","checked_at":"2026-12-30T09:00:00Z"}')
  assert.equal(p.complete, false)
  assert.equal(p.latest, '2026-12-30T10:00:00Z')
  assert.equal(p.failed, 1)
  assert.equal(p.stale, 1)
  readProgress(p, '{"complete":true}')
  assert.equal(p.complete, true)
})

/** 无参数和返回值，空集合被误判为中断或需要等待虚假事件时失败。 */
test('空仓库集合可以直接结束', () => {
  const p = emptyProgress()
  readProgress(p, '{"total":0}')
  readProgress(p, '{"complete":true}')
  assert.equal(p.complete, true)
})
