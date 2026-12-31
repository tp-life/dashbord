/** 项目深读的本机权限回归。只模拟宿主接口，按指定顺序交付响应，不依赖网络或计时。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { registerProjectReader } from '../src/projectReader.ts'

/** 接收 t（Node 测试上下文），返回异步完成通知。旧响应弹窗、撤权漏关或注销后仍可打开时失败。 */
test('撤权、恢复和重新打开时只保留本次授权的项目阅读窗口', async t => {
  globalThis.document = new EventTarget()
  globalThis.window = new EventTarget()
  // 此用例独占 Node 测试进程，移除用于模拟可见页面的临时对象。
  t.after(() => { delete globalThis.document; delete globalThis.window })
  const handlers = new Map()
  const requests = []
  const dialogs = []
  let allowed = true
  /** 接收 name（字符串，宿主事件）和 callback（订阅函数），返回无参清理函数，不抛异常。 */
  function listen(name, callback) {
    handlers.set(name, callback)
    return () => handlers.delete(name)
  }
  const ctx = {
    moduleId: 'codelab',
    capabilities: { provide: (id, handler) => listen(id, handler) },
    route: { subscribe: callback => listen('route', callback) },
    events: { subscribe: callback => listen('events', callback) },
    features: {
      subscribe: callback => listen('features', callback),
      enabled: id => id === 'projects' || id === 'codelab',
      allows: id => id === 'deploy.fs' && allowed,
    },
    /** 接收路径字符串和请求参数，返回由用例手动完成的响应。刻意忽略取消信号，模拟响应已经在途。 */
    apiFetch(path, { signal }) {
      const { promise, resolve } = Promise.withResolvers()
      requests.push({ signal, resolve })
      return promise
    },
    ui: {
      /** 接收弹窗选项，返回请求关闭的函数。动画结束回调由用例稍后触发，不在关闭时同步执行。 */
      openModal({ render, onClose }) {
        const dialog = { repo: render(), onClose, closed: false }
        dialogs.push(dialog)
        return () => { dialog.closed = true }
      },
    },
  }
  const cleanup = registerProjectReader(ctx, repo => () => repo)
  t.after(cleanup)
  const open = handlers.get('codelab.open_project_file.v1')
  /** 无参数，返回一次定位的异步结果。调用者和文件固定，只有权限与响应时序变化。 */
  function locate() {
    return open({ project_id: 'p', head: 'a'.repeat(40), file: 'src/a.go', line: 2 }, { callerId: 'projects' })
  }
  /** 接收 value（布尔值，文件访问许可），无返回值，立即通知订阅者。 */
  function permit(value) {
    allowed = value
    handlers.get('features')()
  }
  const first = locate()
  permit(false)
  assert.ok(requests[0].signal.aborted)
  permit(true)
  const second = locate()
  requests[0].resolve({ repo_id: 'old' })
  assert.deepEqual(await first, { opened: false })
  assert.equal(dialogs.length, 0)
  requests[1].resolve({ repo_id: 'current' })
  assert.deepEqual(await second, { opened: true })
  assert.equal(dialogs[0].repo, 'current')
  permit(false)
  assert.ok(dialogs[0].closed)
  permit(true)
  const third = locate()
  requests[2].resolve({ repo_id: 'next' })
  assert.deepEqual(await third, { opened: true })
  dialogs[0].onClose()
  handlers.get('events')({ type: 'reset' })
  assert.ok(dialogs[1].closed)
  const last = locate()
  cleanup()
  assert.ok(requests[3].signal.aborted)
  requests[3].resolve({ repo_id: 'late' })
  assert.deepEqual(await last, { opened: false })
  assert.equal(dialogs.length, 2)
  assert.equal(handlers.size, 0)
})
