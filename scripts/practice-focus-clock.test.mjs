// 使用 Node 的原生类型擦除执行纯计时规则。测试数据只包含虚构的同会话区间，不构建或启动宿主。
import assert from 'node:assert/strict'
import test from 'node:test'
import { previewClock, cycleLeft } from '../modules/practice/web/src/focusClock.ts'

/** overlap 无参数，无返回值。回执已落库但待交队列仍有原件时，重复区间、交叠休息和截止后的停留必须分别归类。 */
function overlap() {
  const session = {
    started: 100,
    mode: 'timed',
    work: 1,
    seconds: 20,
    break: 20,
    visible_seconds: 41,
    clock: { work: [[100, 120]], counted: [[100, 140]], visible: [[100, 141]] },
  }
  const point = {
    spans: [
      { from: 145, to: 182, rest: false },
      { from: 100, to: 130, rest: false },
      { from: 120, to: 150, rest: true },
    ],
    visible: { from: 130, to: 178 },
  }
  const input = structuredClone({ session, point })
  assert.deepEqual(previewClock(session, [point, point]), { seconds: 45, break: 15, visible_seconds: 78 })
  assert.deepEqual({ session, point }, input)
  assert.equal(previewClock({ ...session, clock: undefined }, [point]), undefined)
  assert.equal(previewClock(session, []), undefined)
}

/** firstRound 无参数，无返回值。新会话空缓存允许从本机观察起算，整轮边界和休息分别使用各自的累计值，结果异常即失败。 */
function firstRound() {
  const session = { started: 100, mode: 'pomodoro', work: 25, rest: 6, seconds: 0, break: 0 }
  const point = {
    spans: [
      { from: 80, to: 1600, rest: false },
      { from: 1600, to: 1905, rest: true },
    ],
  }
  const result = previewClock(session, [point])
  assert.deepEqual(result, { seconds: 1500, break: 305, visible_seconds: 0 })
  assert.equal(cycleLeft(session, true, result.break), 55)
  assert.equal(cycleLeft(session, false, result.seconds), 1500)
}
test('重复回执按区间去重，学习优先，限时不截断前台停留', overlap)
test('新会话离线接续分别计算学习和休息轮次', firstRound)
