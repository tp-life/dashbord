/** 使用内存事件源模拟浏览器冻结与离线。测试不访问真实账号、网络、模型或业务模块。 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { watchSuspension } from '../src/resourceSuspension.ts'

/** 无参数或返回值。切换标签页时须同步取消，普通首次加载或重新聚焦均不得触发清理。 */
test('切后台、离线和历史快照分别中止当前授权，解除订阅后不影响下一项目', () => {
  const page = Object.assign(new EventTarget(), { hidden: false })
  const host = new EventTarget()
  let request = new AbortController()
  /** 无参数或返回值。模拟消费方立即作废当前请求，重复撤权无副作用。 */
  function discard() { request.abort() }
  const release = watchSuspension(page, host, discard)
  host.dispatchEvent(new Event('pageshow'))
  host.dispatchEvent(new Event('focus'))
  assert.equal(request.signal.aborted, false)
  page.hidden = true
  page.dispatchEvent(new Event('visibilitychange'))
  assert.equal(request.signal.aborted, true)

  page.hidden = false
  request = new AbortController()
  page.dispatchEvent(new Event('visibilitychange'))
  host.dispatchEvent(new Event('online'))
  assert.equal(request.signal.aborted, false)
  // 浏览器可能只投递其中一种事件。每次模拟一个独立的新授权，不能依赖先收到隐藏通知。
  const events = [new Event('offline'), new Event('pagehide'), Object.assign(new Event('pageshow'), { persisted: true })]
  for (const event of events) {
    request = new AbortController()
    host.dispatchEvent(event)
    assert.equal(request.signal.aborted, true, event.type)
  }
  release()
  request = new AbortController()
  page.hidden = true
  page.dispatchEvent(new Event('visibilitychange'))
  for (const event of events) host.dispatchEvent(event)
  assert.equal(request.signal.aborted, false)
})

/** 无参数或返回值。已在后台的文档可能没有后续隐藏通知，挂载时就必须拒绝旧预览。 */
test('后台挂载不沿用既有预览', () => {
  const page = Object.assign(new EventTarget(), { hidden: true })
  const request = new AbortController()
  const release = watchSuspension(page, new EventTarget(), () => request.abort())
  assert.equal(request.signal.aborted, true)
  release()
})
