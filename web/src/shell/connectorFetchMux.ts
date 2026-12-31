/**
 * Same-origin `/api/x/*` connector fetch multiplexer (pure in-memory runtime optimization;
 * never persisted and excluded from multi-device sync).
 *
 * Why this exists:
 * Browsers enforce a strict 6-connection HTTP/1.1 limit per origin (`http://127.0.0.1:9527`).
 * External connectors (such as `market-v2`) can mount multiple widgets on the Home workbench
 * alongside a global bottom bar (TickerBar), full page, and right dock. When each widget opens
 * its own `fetch('/api/x/<id>/events', { headers: { Accept: 'text/event-stream' } })` SSE stream,
 * 1 (`/api/events/stream`) + 1 (`TickerBar`) + 4 (Home widgets) = 6/6 connections permanently
 * pinned — starving every remaining Home widget and stalling every other page even after leaving
 * Home (because HomeModule keeps Home mounted in an off-screen portal).
 *
 * Multiplexing identical `/api/x/*` SSE streams into a single upstream connection per URL and
 * coalescing simultaneous burst `GET /api/x/*` reads (invalidated on any non-GET to the same
 * connector) keeps persistent connector streams to 1 and leaves 4 HTTP/1.1 slots free at all times.
 */

const KEEPALIVE_FRAME = new TextEncoder().encode(': keepalive\n\n')
const GET_COALESCE_TTL_MS = 250
const GET_COALESCE_MAX_ENTRIES = 32
const GET_COALESCE_MAX_BYTES = 2 * 1024 * 1024

function toAbortError(reason?: unknown): Error {
  if (reason instanceof Error) return reason
  if (typeof DOMException !== 'undefined') {
    return new DOMException(typeof reason === 'string' ? reason : 'The operation was aborted.', 'AbortError')
  }
  const err = new Error(typeof reason === 'string' ? reason : 'The operation was aborted.')
  err.name = 'AbortError'
  return err
}

function connectorPrefixOf(pathname: string): string | null {
  if (!pathname.startsWith('/api/x/')) return null
  const rest = pathname.slice('/api/x/'.length)
  const slash = rest.indexOf('/')
  const id = slash >= 0 ? rest.slice(0, slash) : rest
  if (!id) return null
  return `/api/x/${id}/`
}

function extractRequestMeta(
  input: RequestInfo | URL,
  init: RequestInit | undefined,
  baseOrigin: string,
): {
  url: URL
  method: string
  headers: Headers
  signal?: AbortSignal
  cache?: RequestCache
  credentials?: RequestCredentials
} | null {
  let rawUrl: string
  let method = 'GET'
  let headers: Headers
  let signal: AbortSignal | undefined
  let cache: RequestCache | undefined
  let credentials: RequestCredentials | undefined

  if (typeof input === 'string') {
    rawUrl = input
    headers = new Headers(init?.headers)
  } else if (input instanceof URL) {
    rawUrl = input.href
    headers = new Headers(init?.headers)
  } else {
    rawUrl = input.url
    method = input.method || 'GET'
    headers = new Headers(input.headers)
    if (init?.headers) {
      new Headers(init.headers).forEach((v, k) => headers.set(k, v))
    }
    signal = input.signal
    cache = input.cache
    credentials = input.credentials
  }

  if (init?.method) method = init.method
  if (init?.signal !== undefined) signal = init.signal ?? undefined
  if (init?.cache !== undefined) cache = init.cache
  if (init?.credentials !== undefined) credentials = init.credentials

  let url: URL
  try {
    url = new URL(rawUrl, baseOrigin)
  } catch {
    return null
  }
  if (url.origin !== baseOrigin) return null
  return { url, method: method.toUpperCase(), headers, signal, cache, credentials }
}

interface SseReadyOk {
  ok: true
  status: number
  statusText: string
  headers: Headers
}

interface SseReadyNonStream {
  ok: false
  status: number
  statusText: string
  headers: Headers
  bodyBytes: ArrayBuffer
}

type SseReadyResult = SseReadyOk | SseReadyNonStream

interface SseSubscriber {
  controller: ReadableStreamDefaultController<Uint8Array>
  closed: boolean
  detachAbort?: () => void
}

interface SharedSseStream {
  key: string
  upstreamAbort: AbortController
  subscribers: Set<SseSubscriber>
  pendingCount: number
  established: boolean
  closed: boolean
  meta?: SseReadyOk
  ready: Promise<SseReadyResult>
}

interface BufferedResponse {
  status: number
  statusText: string
  headers: [string, string][]
  body: ArrayBuffer
}

interface CoalescedGetEntry {
  key: string
  prefix: string
  gen: number
  upstreamAbort: AbortController
  waiters: number
  settled: boolean
  promise: Promise<{ buffered: BufferedResponse } | { passthrough: true }>
}

interface CachedGetEntry {
  prefix: string
  gen: number
  expiresAt: number
  response: BufferedResponse
}

export interface ConnectorFetchMuxOptions {
  baseFetch: typeof fetch
  origin: string
  coalesceTtlMs?: number
}

export function createConnectorFetchMux(opts: ConnectorFetchMuxOptions): typeof fetch {
  const baseFetch = opts.baseFetch
  const baseOrigin = opts.origin
  const coalesceTtlMs = opts.coalesceTtlMs ?? GET_COALESCE_TTL_MS

  const sharedStreams = new Map<string, SharedSseStream>()
  const inflightGets = new Map<string, CoalescedGetEntry>()
  const cachedGets = new Map<string, CachedGetEntry>()
  const connectorGen = new Map<string, number>()

  function getGen(prefix: string): number {
    return connectorGen.get(prefix) ?? 0
  }

  function invalidateConnector(prefix: string): void {
    connectorGen.set(prefix, getGen(prefix) + 1)
    for (const [k, v] of cachedGets) {
      if (v.prefix === prefix) cachedGets.delete(k)
    }
    for (const [k, v] of inflightGets) {
      if (v.prefix === prefix) inflightGets.delete(k)
    }
  }

  function maybeCloseUpstream(shared: SharedSseStream): void {
    if (shared.closed) return
    if (shared.pendingCount > 0 || shared.subscribers.size > 0) return
    shared.closed = true
    if (sharedStreams.get(shared.key) === shared) {
      sharedStreams.delete(shared.key)
    }
    shared.upstreamAbort.abort()
  }

  function closeSubscriber(shared: SharedSseStream, sub: SseSubscriber, err?: unknown): void {
    if (sub.closed) return
    sub.closed = true
    sub.detachAbort?.()
    sub.detachAbort = undefined
    shared.subscribers.delete(sub)
    try {
      if (err !== undefined) sub.controller.error(err)
      else sub.controller.close()
    } catch {
      // Controller already closed/errored by consumer.
    }
    maybeCloseUpstream(shared)
  }

  function finishSharedStream(shared: SharedSseStream, err?: unknown): void {
    if (shared.closed) return
    shared.closed = true
    if (sharedStreams.get(shared.key) === shared) {
      sharedStreams.delete(shared.key)
    }
    for (const sub of [...shared.subscribers]) {
      sub.closed = true
      sub.detachAbort?.()
      sub.detachAbort = undefined
      try {
        if (err !== undefined) sub.controller.error(err)
        else sub.controller.close()
      } catch {
        // Ignore already-closed subscriber stream.
      }
    }
    shared.subscribers.clear()
  }

  async function pumpUpstream(shared: SharedSseStream, reader: ReadableStreamDefaultReader<Uint8Array>): Promise<void> {
    try {
      for (;;) {
        const { done, value } = await reader.read()
        if (done) {
          finishSharedStream(shared)
          return
        }
        if (shared.closed) {
          await reader.cancel().catch(() => {})
          return
        }
        if (!value || value.byteLength === 0) continue
        for (const sub of [...shared.subscribers]) {
          if (sub.closed) continue
          try {
            sub.controller.enqueue(value.slice())
          } catch {
            closeSubscriber(shared, sub)
          }
        }
      }
    } catch (err) {
      if (shared.upstreamAbort.signal.aborted || shared.closed) {
        finishSharedStream(shared)
      } else {
        finishSharedStream(shared, err)
      }
    } finally {
      reader.cancel().catch(() => {})
    }
  }

  function startSharedStream(key: string, headers: Headers, credentials?: RequestCredentials): SharedSseStream {
    const upstreamAbort = new AbortController()
    const upstreamHeaders = new Headers(headers)
    if (!upstreamHeaders.has('accept')) {
      upstreamHeaders.set('accept', 'text/event-stream')
    }

    const shared: SharedSseStream = {
      key,
      upstreamAbort,
      subscribers: new Set(),
      pendingCount: 0,
      established: false,
      closed: false,
      ready: null as unknown as Promise<SseReadyResult>,
    }

    shared.ready = (async (): Promise<SseReadyResult> => {
      try {
        const res = await baseFetch(key, {
          method: 'GET',
          headers: upstreamHeaders,
          credentials: credentials ?? 'same-origin',
          cache: 'no-store',
          signal: upstreamAbort.signal,
        })
        const ct = (res.headers.get('content-type') || '').toLowerCase()
        if (!res.ok || !res.body || !ct.includes('text/event-stream')) {
          if (sharedStreams.get(key) === shared) sharedStreams.delete(key)
          shared.closed = true
          const bodyBytes = await res.arrayBuffer().catch(() => new ArrayBuffer(0))
          return {
            ok: false,
            status: res.status,
            statusText: res.statusText,
            headers: new Headers(res.headers),
            bodyBytes,
          }
        }
        const meta: SseReadyOk = {
          ok: true,
          status: res.status,
          statusText: res.statusText,
          headers: new Headers(res.headers),
        }
        const reader = res.body.getReader()
        shared.established = true
        shared.meta = meta
        // Defer pumping by one microtask so subscribers awaiting `shared.ready` attach before the first read.
        queueMicrotask(() => {
          if (!shared.closed) void pumpUpstream(shared, reader)
          else void reader.cancel().catch(() => {})
        })
        return meta
      } catch (err) {
        if (sharedStreams.get(key) === shared) sharedStreams.delete(key)
        shared.closed = true
        throw err
      }
    })()

    // Prevent unhandled rejection if every subscriber aborts while upstream is failing.
    shared.ready.catch(() => {})
    sharedStreams.set(key, shared)
    return shared
  }

  function attachSubscriber(shared: SharedSseStream, meta: SseReadyOk, sendKeepalive: boolean, signal?: AbortSignal): Response {
    if (shared.closed) {
      const empty = new ReadableStream<Uint8Array>({
        start(c) {
          c.close()
        },
      })
      return new Response(empty, {
        status: meta.status,
        statusText: meta.statusText,
        headers: new Headers(meta.headers),
      })
    }

    let sub: SseSubscriber | null = null
    const stream = new ReadableStream<Uint8Array>({
      start(controller) {
        sub = { controller, closed: false }
        shared.subscribers.add(sub)
        if (sendKeepalive) {
          try {
            controller.enqueue(KEEPALIVE_FRAME.slice())
          } catch {
            closeSubscriber(shared, sub)
            return
          }
        }
        if (signal) {
          const onAbort = () => {
            if (sub) closeSubscriber(shared, sub, toAbortError(signal.reason))
          }
          if (signal.aborted) {
            onAbort()
            return
          }
          signal.addEventListener('abort', onAbort, { once: true })
          sub.detachAbort = () => signal.removeEventListener('abort', onAbort)
        }
      },
      cancel() {
        if (sub) closeSubscriber(shared, sub)
      },
    })

    return new Response(stream, {
      status: meta.status,
      statusText: meta.statusText,
      headers: new Headers(meta.headers),
    })
  }

  async function handleSseFetch(
    key: string,
    headers: Headers,
    credentials: RequestCredentials | undefined,
    signal: AbortSignal | undefined,
  ): Promise<Response> {
    if (signal?.aborted) {
      throw toAbortError(signal.reason)
    }

    let shared = sharedStreams.get(key)
    const alreadyEstablished = Boolean(shared && shared.established && !shared.closed && shared.meta)
    if (!shared || shared.closed) {
      shared = startSharedStream(key, headers, credentials)
    }

    if (alreadyEstablished && shared.meta) {
      return attachSubscriber(shared, shared.meta, true, signal)
    }

    shared.pendingCount++
    let decremented = false
    const releasePending = () => {
      if (decremented) return
      decremented = true
      shared!.pendingCount = Math.max(0, shared!.pendingCount - 1)
    }

    let meta: SseReadyResult
    try {
      if (signal) {
        meta = await new Promise<SseReadyResult>((resolve, reject) => {
          const onAbort = () => reject(toAbortError(signal.reason))
          if (signal.aborted) {
            onAbort()
            return
          }
          signal.addEventListener('abort', onAbort, { once: true })
          shared!.ready.then(
            (res) => {
              signal.removeEventListener('abort', onAbort)
              resolve(res)
            },
            (err) => {
              signal.removeEventListener('abort', onAbort)
              reject(err)
            },
          )
        })
      } else {
        meta = await shared.ready
      }
    } catch (err) {
      releasePending()
      maybeCloseUpstream(shared)
      throw err
    }

    if (signal?.aborted) {
      releasePending()
      maybeCloseUpstream(shared)
      throw toAbortError(signal.reason)
    }

    if (!meta.ok) {
      releasePending()
      return new Response(meta.bodyBytes.slice(0), {
        status: meta.status,
        statusText: meta.statusText,
        headers: new Headers(meta.headers),
      })
    }

    // Attach BEFORE decrementing pendingCount so maybeCloseUpstream never observes 0/0 mid-handoff.
    const resp = attachSubscriber(shared, meta, false, signal)
    releasePending()
    return resp
  }

  function makeBufferedResponse(b: BufferedResponse): Response {
    return new Response(b.body.slice(0), {
      status: b.status,
      statusText: b.statusText,
      headers: new Headers(b.headers),
    })
  }

  function storeCachedGet(key: string, entry: CachedGetEntry): void {
    if (coalesceTtlMs <= 0) return
    if (cachedGets.size >= GET_COALESCE_MAX_ENTRIES) {
      const oldest = cachedGets.keys().next().value
      if (oldest !== undefined) cachedGets.delete(oldest)
    }
    cachedGets.set(key, entry)
  }

  async function handleCoalescedGet(
    input: RequestInfo | URL,
    init: RequestInit | undefined,
    prefix: string,
    key: string,
    signal: AbortSignal | undefined,
  ): Promise<Response> {
    if (signal?.aborted) {
      throw toAbortError(signal.reason)
    }

    const currentGen = getGen(prefix)
    const cached = cachedGets.get(key)
    if (cached) {
      if (cached.gen === currentGen && Date.now() < cached.expiresAt) {
        return makeBufferedResponse(cached.response)
      }
      cachedGets.delete(key)
    }

    let entry = inflightGets.get(key)
    if (!entry || entry.gen !== currentGen) {
      const upstreamAbort = new AbortController()
      const nextInit: RequestInit = { ...init, signal: upstreamAbort.signal }
      const newEntry: CoalescedGetEntry = {
        key,
        prefix,
        gen: currentGen,
        upstreamAbort,
        waiters: 0,
        settled: false,
        promise: null as unknown as CoalescedGetEntry['promise'],
      }
      newEntry.promise = (async () => {
        try {
          const res = await baseFetch(input, nextInit)
          const ct = (res.headers.get('content-type') || '').toLowerCase()
          if (ct.includes('text/event-stream')) {
            // Unexpected SSE response without Accept header: do not buffer.
            void res.body?.cancel().catch(() => {})
            return { passthrough: true as const }
          }
          const body = await res.arrayBuffer()
          const headers: [string, string][] = []
          res.headers.forEach((v, k) => headers.push([k, v]))
          const buffered: BufferedResponse = {
            status: res.status,
            statusText: res.statusText,
            headers,
            body,
          }
          if (res.ok && body.byteLength <= GET_COALESCE_MAX_BYTES && getGen(prefix) === currentGen) {
            storeCachedGet(key, {
              prefix,
              gen: currentGen,
              expiresAt: Date.now() + coalesceTtlMs,
              response: buffered,
            })
          }
          return { buffered }
        } finally {
          newEntry.settled = true
          if (inflightGets.get(key) === newEntry) {
            inflightGets.delete(key)
          }
        }
      })()
      newEntry.promise.catch(() => {})
      inflightGets.set(key, newEntry)
      entry = newEntry
    }

    entry.waiters++
    let released = false
    const releaseWaiter = () => {
      if (released) return
      released = true
      entry!.waiters = Math.max(0, entry!.waiters - 1)
      if (entry!.waiters === 0 && !entry!.settled) {
        if (inflightGets.get(key) === entry) inflightGets.delete(key)
        entry!.upstreamAbort.abort()
      }
    }

    try {
      const outcome = signal
        ? await new Promise<{ buffered: BufferedResponse } | { passthrough: true }>((resolve, reject) => {
            const onAbort = () => reject(toAbortError(signal.reason))
            if (signal.aborted) {
              onAbort()
              return
            }
            signal.addEventListener('abort', onAbort, { once: true })
            entry!.promise.then(
              (v) => {
                signal.removeEventListener('abort', onAbort)
                resolve(v)
              },
              (e) => {
                signal.removeEventListener('abort', onAbort)
                reject(e)
              },
            )
          })
        : await entry.promise
      releaseWaiter()
      if ('passthrough' in outcome) {
        return baseFetch(input, init)
      }
      return makeBufferedResponse(outcome.buffered)
    } catch (err) {
      releaseWaiter()
      throw err
    }
  }

  return function multiplexedFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    const meta = extractRequestMeta(input, init, baseOrigin)
    if (!meta) return baseFetch(input, init)

    const prefix = connectorPrefixOf(meta.url.pathname)
    if (!prefix) return baseFetch(input, init)

    if (meta.method !== 'GET') {
      invalidateConnector(prefix)
      return baseFetch(input, init)
    }

    const accept = (meta.headers.get('accept') || '').toLowerCase()
    const pathKey = meta.url.pathname + meta.url.search
    if (accept.includes('text/event-stream')) {
      return handleSseFetch(pathKey, meta.headers, meta.credentials, meta.signal)
    }

    const cacheControl = (meta.headers.get('cache-control') || '').toLowerCase()
    if (meta.cache === 'no-store' || cacheControl.includes('no-store') || meta.headers.has('range')) {
      return baseFetch(input, init)
    }

    const getKey = accept ? `${pathKey}\0${accept}` : pathKey
    return handleCoalescedGet(input, init, prefix, getKey, meta.signal)
  }
}

const INSTALLED = Symbol.for('dashbord.connectorFetchMuxInstalled')

/** Installs the same-origin `/api/x/*` fetch multiplexer once on `globalThis.fetch`. */
export function installConnectorFetchMux(): void {
  if (typeof globalThis.fetch !== 'function' || typeof location === 'undefined') return
  const g = globalThis as unknown as Record<symbol, boolean>
  if (g[INSTALLED]) return
  g[INSTALLED] = true
  const origFetch = globalThis.fetch.bind(globalThis)
  globalThis.fetch = createConnectorFetchMux({
    baseFetch: origFetch,
    origin: location.origin,
  })
}
