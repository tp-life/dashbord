/** 验证播放器的真实模式选择、失败暂停、显式授权和重试。仅替换宿主边界，测试不访问网络和声卡。 */
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { registerHooks } from 'node:module'
import { setImmediate } from 'node:timers/promises'

/** 为播放器提供测试用的宿主接口。模块标识为字符串，返回内联模块地址，未知模块交给默认解析器。 */
const hooks = registerHooks({
  resolve(name, context, next) {
    const stubs = {
      react: 'export const useSyncExternalStore = () => {}',
      '../runtime': `export const claimMediaPlayback=()=>{}, onOtherMediaPlay=()=>{}, reportVoiceActive=()=>{},
        aiApi={settings: async()=>({tts_base_url:'https://example.invalid',tts_model:'mock',tts_voice:'demo'})}`,
      '../api': 'export const rssApi={settings:async()=>({})}',
      './text': "export const detectLang=()=> 'zh'",
    }
    if (!Object.hasOwn(stubs, name)) return next(name, context)
    return { shortCircuit: true, url: 'data:text/javascript,' + encodeURIComponent(stubs[name]) }
  },
})

const prefs = new Map([['dashbord_listen_mode', 'local']])
globalThis.window = { addEventListener() {}, clearTimeout, confirm: () => false }
Object.defineProperty(globalThis, 'localStorage', { value: { getItem: (key) => prefs.get(key), setItem: (key, value) => prefs.set(key, value) }, configurable: true })
const { narrator } = await import('../src/listen/narrator.ts')
hooks.deregister()

/** 构造独立的两句书籍源，无参数，返回阅读源。首句合成失败时第二句不得由云端预取。 */
function source() {
  return { key: 'book:1', title: '离线书', next: async () => [{ text: '第一句', pauseAfter: 0 }, { text: '第二句', pauseAfter: 0 }] }
}

test('已选本地模式时，状态不可用或合成失败都暂停，重试仍走本机，明确同意后才切到云端', async (t) => {
  const paths = []
  let available = false
  // 隔离宿主请求，地址为字符串，返回模拟响应；测试不发起外部传输。
  t.mock.method(globalThis, 'fetch', async (path) => {
    if (path.endsWith('/status')) return Response.json({ ready: available, installed: true, enabled: true })
    paths.push(path)
    return Response.json({ error: '本机故障' }, { status: 502 })
  })
  t.mock.method(console, 'error', () => {})
  await narrator.start(source())
  assert.equal(narrator.getState().status, 'paused')
  assert.deepEqual(paths, [])
  available = true
  await narrator.start(source())
  await setImmediate()
  assert.equal(narrator.getState().status, 'paused')
  assert.equal(narrator.getState().mode, 'local')
  narrator.resume()
  await setImmediate()
  assert.deepEqual(paths, ['/api/local-models/tts/speech', '/api/local-models/tts/speech'])
  narrator.setMode('cloud')
  assert.equal(narrator.getState().mode, 'local')
  window.confirm = () => true
  narrator.setMode('cloud')
  narrator.resume()
  await setImmediate()
  assert.equal(paths.at(-1), '/api/ai/speech')
  narrator.stop()
})

/** 在正文请求未完成时模拟宿主禁用事件，验证请求被取消且没有改发云端。 */
test('播放中禁用模型会撤销当前请求并停在原句', async (t) => {
  prefs.set('dashbord_listen_mode', 'local')
  let enabled = true
  let active
  const requests = []
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    if (url.endsWith('/status')) return Response.json({ ready: enabled, installed: true, enabled, can_install: true, voice: 'mei' })
    requests.push(url)
    active = options.signal
    return new Promise((_, reject) => active.addEventListener('abort', () => reject(active.reason), { once: true }))
  })
  await narrator.start(source())
  await setImmediate()
  assert.equal(active.aborted, false)
  enabled = false
  await narrator.refreshLocalStatus()
  await setImmediate()
  assert.equal(active.aborted, true)
  assert.equal(narrator.getState().status, 'paused')
  assert.equal(narrator.getState().current.text, '第一句')
  assert.deepEqual(requests, ['/api/local-models/tts/speech'])
  narrator.stop()
})

/** 独立宿主不提供本机模型接口时，首次听书仍可使用已配置的声音。 */
test('未提供模型能力的宿主仍能首次听书，明确选择本机时继续保护正文', async (t) => {
  prefs.delete('dashbord_listen_mode')
  const requests = []
  t.mock.method(globalThis, 'fetch', async (url) => {
    if (url.endsWith('/status')) return new Response(null, { status: 404 })
    requests.push(url)
    return new Response(null, { status: 503 })
  })
  t.mock.method(console, 'error', () => {})
  await narrator.start(source())
  await setImmediate()
  assert.deepEqual(requests, ['/api/ai/speech'])
  prefs.set('dashbord_listen_mode', 'local')
  await narrator.start(source())
  assert.equal(narrator.getState().status, 'paused')
  assert.deepEqual(requests, ['/api/ai/speech'])
  narrator.stop()
})
