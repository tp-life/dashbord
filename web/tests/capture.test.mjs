/** 使用真实队列代码和内存 IndexedDB 验证网页、扩展的断网重放与凭据隔离。 */
import 'fake-indexeddb/auto'
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { makeCapture, submitCapture, flushOfflineQueue, discardFailedCapture } from '../src/shell/offlineQueue.ts'
import { extractRoutes } from '../../modules/codelab/web/src/httpRoutes.ts'
import { saveClip, retryClips, discardClip, duplicateClip, pendingClips } from '../../extension/lib.js'

/** 模拟同一浏览器切换在线状态。online 为布尔值，无返回值，属性设置失败即测试失败。 */
function connection(online) {
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: online })
}

test('离线跨日重放保留原始时间，登录失效、错误页面和过期确认都不能误删队列', async () => {
  connection(false)
  const first = makeCapture('note', '离线闪记', new Date(2026, 11, 27, 23, 59))
  const second = makeCapture('todo', '待办')
  assert.equal(JSON.parse(first.body).date, '2026-12-27')
  assert.equal(JSON.parse(first.body).time, '23:59')
  assert.throws(() => makeCapture('collect', 'file:///tmp/x'))
  await Promise.all([submitCapture(first), submitCapture(second)])
  assert.equal((await flushOfflineQueue()).count, 2)
  connection(true)
  globalThis.fetch = async () => Response.json({}, { status: 401 })
  const failed = await flushOfflineQueue()
  assert.equal(failed.blocked, first.id)
  globalThis.fetch = async () => new Response('<html>登录</html>')
  assert.equal((await flushOfflineQueue()).count, 2)
  await discardFailedCapture(failed.blocked)
  await discardFailedCapture(failed.blocked)
  globalThis.fetch = async (path, options) => {
    assert.equal(path, '/api/schedule/todos')
    assert.equal(options.headers['Idempotency-Key'], second.id)
    return Response.json({ id: 'todo-id' })
  }
  assert.equal((await flushOfflineQueue()).count, 0)
})

test('首次提交和重试采用同一幂等键，在线业务拒绝交给编辑器处理', async () => {
  connection(true)
  const entry = makeCapture('collect', 'https://example.org/')
  const keys = []
  globalThis.fetch = async (_, options) => {
    keys.push(options.headers['Idempotency-Key'])
    if (keys.length === 1) throw new Error('连接中断')
    return Response.json({ item: { id: 'saved' } })
  }
  assert.equal(await submitCapture(entry), 1)
  assert.equal((await flushOfflineQueue()).count, 0)
  assert.deepEqual(keys, [entry.id, entry.id])
  globalThis.fetch = async () => Response.json({ error: '重复收藏' }, { status: 409 })
  await assert.rejects(submitCapture(makeCapture('collect', 'https://example.org/')), /重复收藏/)
  assert.equal((await flushOfflineQueue()).count, 0)
})

test('并发写满一百条时拒绝新请求，旧队头仍在', async () => {
  connection(false)
  const rows = Array.from({ length: 101 }, (_, i) => makeCapture('note', String(i)))
  const results = await Promise.allSettled(rows.map(submitCapture))
  assert.equal(results.filter((r) => r.status === 'rejected').length, 1)
  connection(true)
  globalThis.fetch = async () => Response.json({}, { status: 403 })
  const failed = await flushOfflineQueue()
  assert.equal(failed.count, 100)
  assert.equal(failed.blocked, rows[0].id)
})

test('扩展换令牌后不补发旧剪藏，恢复原连接后只在收到业务确认时移除', async () => {
  const cfg = { base: 'https://example.org', token: 'test-a' }
  const stored = {}
  globalThis.chrome = {
    storage: {
      local: {
        get: async (keys) => (keys ? cfg : stored),
        set: async (values) => Object.assign(stored, values),
        remove: async (key) => {
          delete stored[key]
        },
      },
    },
  }
  Object.defineProperty(navigator, 'locks', { configurable: true, value: { request: (_, action) => action() } })
  const requests = []
  globalThis.fetch = async (_, init) => {
    requests.push(init.headers['Idempotency-Key'])
    if (requests.length === 1) throw new Error('离线')
    if (requests.length === 2) return Response.json({}, { status: 403 })
    return Response.json({ item: { id: 'saved' } })
  }
  assert.equal((await saveClip({ kind: 'text', content: '摘抄' }, cfg)).queued, true)
  assert.ok(!JSON.stringify(stored).includes(cfg.token))
  cfg.token = 'test-b'
  await retryClips()
  assert.equal(requests.length, 1)
  cfg.token = 'test-a'
  assert.equal(await retryClips(), 1)
  const [failed] = await pendingClips()
  assert.match(failed.reason, /权限/)
  cfg.token = 'test-b'
  assert.deepEqual(await pendingClips(), [])
  await assert.rejects(discardClip(failed.key), /连接已切换/)
  cfg.token = 'test-a'
  assert.equal(await retryClips(), 0)
  assert.equal(new Set(requests).size, 1)
  assert.deepEqual(stored, {})
})

test('静态路由去重并转换命名参数，跳过跨域路径、动态表达式和注释', () => {
  const source = [
    'router.get("/items/:id", getItem)',
    'r.GET("/items/{id}", getItem)',
    'mux.HandleFunc("POST /items", handler)',
    'router.get("//example.org/items", handler)',
    'router.get(prefix + "/items", handler)',
    '// router.delete("/remove", handler)',
  ].join('\n')
  assert.deepEqual(extractRoutes(source), [
    { method: 'GET', path: '/items/{id}' },
    { method: 'POST', path: '/items' },
  ])
})

/** 仅服务端明确返回重复条目时才允许提示新建副本。模块停用和幂等冲突不属于重复链接。 */
test('剪藏准确区分三种冲突，明确拒绝时不进入离线队列', async () => {
  const cfg = { base: 'https://example.invalid', token: 'dbt_local_test' }
  const body = { kind: 'link', url: 'https://example.invalid/clip' }
  for (const [reply, duplicate] of [
    [{ error: 'module_disabled', module: 'collect' }, false],
    [{ error: '幂等键冲突' }, false],
    [{ error: '重复链接', duplicates: [{ id: 'old' }] }, true],
  ]) {
    globalThis.fetch = async () => Response.json(reply, { status: 409 })
    await assert.rejects(saveClip(body, cfg), err => {
      assert.equal(err.status, 409)
      assert.equal(duplicateClip(err), duplicate)
      if (reply.module) assert.match(err.message, /启用「收藏」/)
      return true
    })
  }
})
