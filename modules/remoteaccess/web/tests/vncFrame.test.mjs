/** 用虚拟时钟验证首屏恢复的请求次数和退出条件，测试像素均在内存中生成。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { watchVncFrame } from '../src/vncFrame.ts'

/**
 * 创建独立的画布和 WebSocket 替身。t 为 Node 测试上下文，负责恢复计时器、全局对象和监听。
 * 返回可控的像素、通道、状态及报文记录。未按约定构造帧时由断言报告错误。
 */
function monitor(t) {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 0 })
  t.mock.method(performance, 'now', Date.now)
  const pixels = new Uint8ClampedArray(4)
  const messages = []
  const packets = []
  const socket = new EventTarget()
  socket.readyState = WebSocket.OPEN
  /** 保存测试客户端发出的二进制帧（ArrayBuffer），无返回值，格式错误由 DataView 报错。 */
  socket.send = buffer => { packets.push(new DataView(buffer)) }
  // 每个测试在顶层串行执行，卸载时还原 Node 环境，避免影响后续用例。
  globalThis.window = globalThis
  globalThis.document = {
    /** 返回只读测试画布，不接收参数，无异常。用同一像素模拟首帧迟到。 */
    createElement: () => ({ getContext: () => ({ drawImage() {}, getImageData: () => ({ data: pixels }) }) }),
  }
  const watcher = watchVncFrame(socket, { width: 2560, height: 1440 }, msg => messages.push(msg))
  t.after(() => {
    watcher.stop()
    delete globalThis.window
    delete globalThis.document
  })
  /** 按 100 毫秒推进虚拟时间，参数 ms 是测试时长，返回空。分步推进确保嵌套定时器按序运行。 */
  function advance(ms) {
    for (let elapsed = 0; elapsed < ms; elapsed += 100) t.mock.timers.tick(100)
  }
  return { socket, pixels, messages, packets, watcher, advance }
}

/** t 为测试上下文。验证持续黑屏的上限和迟到画面，断言失败时报错，无返回值。 */
test('持续黑屏只自动补两次整屏，迟到画面可清除提示', t => {
  const { socket, pixels, messages, packets, advance } = monitor(t)
  pixels.set([0, 0, 0, 255])
  advance(30000)
  assert.match(messages.at(-1), /黑色/)
  assert.deepEqual(packets.map(packet => packet.getUint8(0)), [3, 2, 3])
  for (const packet of [packets[0], packets[2]]) {
    assert.equal(packet.getUint8(1), 0)
    assert.equal(packet.getUint16(6), 2560)
    assert.equal(packet.getUint16(8), 1440)
  }
  pixels[1] = 200
  socket.dispatchEvent(new Event('message'))
  advance(2200)
  assert.equal(messages.at(-1), undefined)
  assert.equal(packets.length, 3)
})

/** t 为测试上下文。验证无帧提示和销毁后的隔离，断言失败时报错，无返回值。 */
test('没有首帧时区分透明画布，结束后不再发送或更新状态', t => {
  const { socket, messages, packets, watcher, advance } = monitor(t)
  advance(12000)
  assert.match(messages.at(-1), /尚未绘出/)
  watcher.refresh()
  assert.equal(packets.length, 5)
  watcher.stop()
  const count = messages.length
  watcher.refresh()
  socket.dispatchEvent(new Event('message'))
  advance(12000)
  assert.equal(messages.length, count)
  assert.equal(packets.length, 5)
})

/** t 为测试上下文。验证正常首帧不产生额外流量，断言失败时报错，无返回值。 */
test('正常首帧不补帧，已断开的通道忽略手动刷新', t => {
  const { socket, pixels, messages, packets, watcher, advance } = monitor(t)
  pixels.set([20, 20, 20, 255])
  advance(12000)
  assert.equal(messages.at(-1), undefined)
  socket.readyState = WebSocket.CLOSED
  watcher.refresh()
  assert.equal(packets.length, 0)
})
