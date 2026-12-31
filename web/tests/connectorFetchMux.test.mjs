/** 验证连接器 SSE 多路复用与高频 GET 合并：防止首页多插件组件耗尽浏览器 HTTP/1.1 的 6 连接上限。 */
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createConnectorFetchMux } from '../src/shell/connectorFetchMux.ts'

const ORIGIN = 'http://127.0.0.1:9527'
const enc = new TextEncoder()
const dec = new TextDecoder()

function makeControlledSse(onAbort) {
  let controller
  const body = new ReadableStream({
    start(c) {
      controller = c
    },
    cancel() {
      onAbort?.()
    },
  })
  const response = new Response(body, {
    status: 200,
    headers: { 'Content-Type': 'text/event-stream; charset=utf-8' },
  })
  return {
    response,
    push(text) {
      controller.enqueue(enc.encode(text))
    },
    close() {
      controller.close()
    },
  }
}

async function readChunkText(reader) {
  const { done, value } = await reader.read()
  if (done) return null
  return dec.decode(value)
}

test('五个连接器组件订阅同一 SSE 地址只建立一条上游连接，全部组件同步收到推送', async () => {
  let upstreamCount = 0
  let upstreamAborted = 0
  let currentSse = null

  const muxFetch = createConnectorFetchMux({
    origin: ORIGIN,
    baseFetch: async (url, init) => {
      upstreamCount++
      assert.equal(url, '/api/x/market-v2/events')
      currentSse = makeControlledSse()
      init?.signal?.addEventListener('abort', () => {
        upstreamAborted++
      })
      return currentSse.response
    },
  })

  const ctls = Array.from({ length: 5 }, () => new AbortController())
  const responses = await Promise.all(
    ctls.map((c) => muxFetch('/api/x/market-v2/events', { signal: c.signal, headers: { Accept: 'text/event-stream' } })),
  )
  assert.equal(upstreamCount, 1)

  const readers = responses.map((r) => r.body.getReader())
  currentSse.push('event: changed\ndata: {}\n\n')

  const texts = await Promise.all(readers.map(readChunkText))
  assert.deepEqual(texts, Array(5).fill('event: changed\ndata: {}\n\n'))

  // 第 6 个晚加入的订阅者复用既有流并立即收到 keepalive，不新增上游连接。
  const lateCtl = new AbortController()
  const lateRes = await muxFetch('/api/x/market-v2/events', {
    signal: lateCtl.signal,
    headers: { Accept: 'text/event-stream' },
  })
  assert.equal(upstreamCount, 1)
  const lateReader = lateRes.body.getReader()
  assert.equal(await readChunkText(lateReader), ': keepalive\n\n')

  currentSse.push('event: changed\ndata: {"v":2}\n\n')
  assert.equal(await readChunkText(lateReader), 'event: changed\ndata: {"v":2}\n\n')
  await Promise.all(readers.map(readChunkText))

  // 中止前 5 个订阅者不会中断上游流；最后一个订阅者中止后立即释放上游连接。
  for (const c of ctls) c.abort()
  assert.equal(upstreamAborted, 0)

  lateCtl.abort()
  assert.equal(upstreamAborted, 1)

  // 释放后再次订阅应建立新的上游连接。
  const freshCtl = new AbortController()
  await muxFetch('/api/x/market-v2/events', {
    signal: freshCtl.signal,
    headers: { Accept: 'text/event-stream' },
  })
  assert.equal(upstreamCount, 2)
  freshCtl.abort()
  assert.equal(upstreamAborted, 2)
})

test('SSE 连接建立期间部分订阅者取消不影响其他订阅者，全部取消则中止上游', async () => {
  let resolveUpstream
  let upstreamAborted = 0
  let upstreamCount = 0

  const muxFetch = createConnectorFetchMux({
    origin: ORIGIN,
    baseFetch: (_url, init) => {
      upstreamCount++
      init?.signal?.addEventListener('abort', () => {
        upstreamAborted++
      })
      return new Promise((resolve) => {
        resolveUpstream = resolve
      })
    },
  })

  const c1 = new AbortController()
  const c2 = new AbortController()
  const p1 = muxFetch('/api/x/market-v2/events', { signal: c1.signal, headers: { Accept: 'text/event-stream' } })
  const p2 = muxFetch('/api/x/market-v2/events', { signal: c2.signal, headers: { Accept: 'text/event-stream' } })
  assert.equal(upstreamCount, 1)

  c1.abort()
  await assert.rejects(p1, (err) => err?.name === 'AbortError')
  assert.equal(upstreamAborted, 0)

  const sse = makeControlledSse()
  resolveUpstream(sse.response)
  const r2 = await p2
  assert.equal(r2.status, 200)
  c2.abort()
  assert.equal(upstreamAborted, 1)
})

test('SSE 上游返回非 200 错误时向所有等待者返回独立响应并允许后续重试', async () => {
  let calls = 0
  const muxFetch = createConnectorFetchMux({
    origin: ORIGIN,
    baseFetch: async () => {
      calls++
      if (calls === 1) {
        return new Response('unavailable', { status: 503, headers: { 'Content-Type': 'text/plain' } })
      }
      return makeControlledSse().response
    },
  })

  const [r1, r2] = await Promise.all([
    muxFetch('/api/x/market-v2/events', { headers: { Accept: 'text/event-stream' } }),
    muxFetch('/api/x/market-v2/events', { headers: { Accept: 'text/event-stream' } }),
  ])
  assert.equal(calls, 1)
  assert.equal(r1.status, 503)
  assert.equal(r2.status, 503)
  assert.equal(await r1.text(), 'unavailable')
  assert.equal(await r2.text(), 'unavailable')

  const ctl = new AbortController()
  const r3 = await muxFetch('/api/x/market-v2/events', { signal: ctl.signal, headers: { Accept: 'text/event-stream' } })
  assert.equal(calls, 2)
  assert.equal(r3.status, 200)
  ctl.abort()
})

test('并发相同连接器 GET 请求合并为单次上游请求，且任意写请求立即失效微缓存', async () => {
  let getCalls = 0
  let postCalls = 0
  let version = 1

  const muxFetch = createConnectorFetchMux({
    origin: ORIGIN,
    coalesceTtlMs: 300,
    baseFetch: async (url, init) => {
      const method = (init?.method || 'GET').toUpperCase()
      if (method === 'POST') {
        postCalls++
        version++
        return Response.json({ ok: true })
      }
      getCalls++
      await new Promise((r) => setTimeout(r, 10))
      return Response.json({ version, url: String(url) })
    },
  })

  // 5 个组件同时拉取 state，只发 1 次上游 GET，且各自都能独立解析 JSON。
  const batch = await Promise.all(
    Array.from({ length: 5 }, () => muxFetch('/api/x/market-v2/state')),
  )
  assert.equal(getCalls, 1)
  const payloads = await Promise.all(batch.map((r) => r.json()))
  assert.deepEqual(payloads.map((p) => p.version), [1, 1, 1, 1, 1])

  // 250ms 微缓存窗口内直接复用，不发新请求。
  const cachedRes = await muxFetch('/api/x/market-v2/state')
  assert.equal(getCalls, 1)
  assert.equal((await cachedRes.json()).version, 1)

  // 发送写命令后必须立即失效该连接器的微缓存，下一次 GET 拉到最新数据。
  await muxFetch('/api/x/market-v2/command', { method: 'POST', body: '{}' })
  assert.equal(postCalls, 1)
  const freshRes = await muxFetch('/api/x/market-v2/state')
  assert.equal(getCalls, 2)
  assert.equal((await freshRes.json()).version, 2)
})

test('非 /api/x/ 接口与跨域请求透传不拦截', async () => {
  let calls = 0
  const muxFetch = createConnectorFetchMux({
    origin: ORIGIN,
    baseFetch: async () => {
      calls++
      return Response.json({ n: calls })
    },
  })

  const [a, b] = await Promise.all([muxFetch('/api/notes'), muxFetch('/api/notes')])
  assert.equal(calls, 2)
  assert.deepEqual([await a.json(), await b.json()], [{ n: 1 }, { n: 2 }])

  await Promise.all([
    muxFetch('https://example.com/api/x/market-v2/state'),
    muxFetch('https://example.com/api/x/market-v2/state'),
  ])
  assert.equal(calls, 4)
})
