/** 运行摘要在固定时钟上计算，样本只使用部署自身的概览投影。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { inspectionViews } from '../src/inspection.ts'

const at = '2026-12-30T09:00:00Z'
const now = Date.parse(at)

/** 无参数和返回值。离线主机、探活与实例状态混用，或过期后仍显示在线时断言失败。 */
test('不同采样时钟独立过期，记录版本与旧失败不构成当前异常', () => {
  const data = {
    hosts: [{ id: 'host', status: 'online', last_checked_at: at }],
    deployments: [{ id: 'app', host_id: 'host', health_check_type: 'http', current_release: 'v1' }],
    signals: { app: { checked_at: at, reachable: true, pointer: 'matched', status: 'running',
      health_at: '2026-12-30T08:59:00Z', health: 'passed', failed: 2, unverified: 1 } },
  }
  const initial = inspectionViews(data, now, 'local')
  assert.equal(initial.wait, 240000)
  assert.equal(initial.views.get('app').problem, false)
  const aging = inspectionViews(data, now + 240000, 'local').views.get('app')
  assert.equal(aging.check, '未知')
  assert.equal(aging.status, 'running')
  const expired = inspectionViews(data, now + 300000, 'local').views.get('app')
  assert.equal(expired.status, 'unknown')
  assert.equal(expired.pointer, undefined)
  assert.equal(expired.resources, undefined)
  assert.equal(expired.failed, 2)
  data.hosts[0] = { id: 'host', status: 'offline', last_checked_at: '2026-12-30T09:00:01Z' }
  const offline = inspectionViews(data, now + 1000, 'local').views.get('app')
  assert.equal(offline.problem, true)
  assert.equal(offline.status, 'unknown')
  assert.equal(offline.check, '未知')
})

/** 无参数与返回值。本机没有机器档案时不能误报丢失，运行中的实例探活失败仍应提示。 */
test('本机探活与配置漂移可以独立标记异常', () => {
  const app = { checked_at: at, reachable: true, status: 'running', health_at: at, health: 'failed' }
  const data = { hosts: [], deployments: [{ id: 'app', host_id: 'local', health_check_type: 'tcp' }], signals: { app } }
  const view = inspectionViews(data, now, 'local').views.get('app')
  assert.equal(view.status, 'running')
  assert.equal(view.problem, true)
  app.health = 'passed'
  assert.equal(inspectionViews(data, now, 'local').views.get('app').problem, false)
  app.pointer = 'drift'
  assert.equal(inspectionViews(data, now, 'local').views.get('app').problem, true)
  assert.equal(inspectionViews(data, now, 'local').views.get('app').check, '未知')
})

/** 无参数、无返回值。两个时间落在同一毫秒时，只有一方可达不能当作实例恢复，否则断言失败。 */
test('同一毫秒的离线证据优先于在线标记', () => {
  const host = { id: 'host', status: 'offline', last_checked_at: at }
  const app = { checked_at: at, reachable: true, status: 'running', health_at: at, health: 'passed' }
  const data = { hosts: [host], deployments: [{ id: 'app', host_id: 'host', health_check_type: 'http' }], signals: { app } }
  for (const online of [false, true]) {
    host.status = online ? 'online' : 'offline'
    app.reachable = !online
    const view = inspectionViews(data, now, 'local').views.get('app')
    assert.equal(view.problem, true)
    assert.equal(view.reach, '不可达')
    assert.equal(view.check, '未知')
    assert.equal(view.status, 'unknown')
  }
})
