// 使用不可变的项目修订验证进度投影。只检查已有验收证据如何显示，不代替容器内的编译和运行。
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { cacheProgress } from '../modules/practice/web/src/cacheProgress.ts'

/** history 接收三个难度中的一个字符串，返回八次累计通过、一次跨模式保存与一次原阶段失败。仅构造投影输入，无外部错误。 */
function history(mode) {
  const rows = []
  for (let stage = 1; stage <= 8; stage++) {
    rows.push({ id: String(stage), seq: stage, at: stage, parents: stage === 1 ? [] : [String(stage - 1)], work: { stage, mode } })
  }
  const accepted = rows.map(v => v.id)
  rows.push({ id: 'switch', seq: 9, at: 9, parents: ['8'], work: { stage: 3, mode: mode === '教程' ? '独立' : '教程' } })
  rows.push({ id: 'fail', seq: 10, at: 1, parents: ['switch'], work: { stage: 3, mode } })
  return { rows, accepted, missing: false }
}

/** verify 无参数，无返回值。最新失败、并发冲突、合并或上游缺失被误判为已通过时抛出断言。 */
function verify() {
  for (const mode of ['教程', '挑战', '独立']) {
    const data = history(mode)
    assert.equal(cacheProgress(mode, { ...data, rows: data.rows.slice(0, 8) }).done.size, 8)
    const failed = cacheProgress(mode, data)
    assert.equal(failed.done.size, 7)
    assert.equal(failed.done.has(3), false)
    assert.equal(failed.previous.get(3).id, '3')
    data.rows.push({ ...data.rows.at(-1), id: 'peer', at: 12 })
    data.accepted.push('peer')
    const conflict = cacheProgress(mode, data)
    assert.equal(conflict.latest.get(3).length, 2)
    assert.equal(conflict.done.has(3), false)
    data.rows.push({ ...data.rows.at(-1), id: 'merged', seq: 11, parents: ['fail', 'peer'] })
    data.accepted.push('merged')
    assert.equal(cacheProgress(mode, data).done.size, 8)
    assert.equal(cacheProgress(mode, { ...data, missing: true }).done.size, 0)
  }
}
test('三档缓存实战分别按当前分支判断进度，保留旧验收', verify)
