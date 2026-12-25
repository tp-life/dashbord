// A book file read over HTTP Range requests, so opening a 30 MB book on a remote panel fetches only
// the parts on screen. It has the Blob surface foliate-js uses (size / name / type / slice), and
// read() for pdf.js. Servers or proxies without Range support fall back to one full download.

/** Books up to this size are simply downloaded whole. */
const SMALL_FILE = 1 << 20
/**
 * Requests running at once. HTTP/1.1 allows six connections per host, and API calls need one;
 * HTTP/2 and 3 (the panel behind Caddy) share a single connection.
 */
const maxParallel = () => {
  const nav = performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming | undefined
  return /^h[23]/.test(nav?.nextHopProtocol || '') ? 24 : 5
}
/** Read from both ends on opening. */
const EDGE = 64 << 10
/** Chunks kept in memory (least recently used go first). */
const CACHE_BYTES = 64 << 20

interface Tuning {
  chunk: number
  /** Smallest request, to save round trips on scattered small reads. */
  minFetch: number
  /** Most to read ahead when a file is being read front to back. */
  maxAhead: number
}

const TUNING: Record<'epub' | 'pdf', Tuning> = {
  epub: { chunk: 64 << 10, minFetch: 256 << 10, maxAhead: 1 << 20 },
  // pdf.js groups its own reads. On opening it may look at every page object, and those can be spread
  // over the whole file between the page images: small chunks keep that cheap.
  pdf: { chunk: 8 << 10, minFetch: 8 << 10, maxAhead: 256 << 10 },
}

class HttpError extends Error {
  constructor(readonly status: number) {
    super(status === 404 ? '这本书的文件不在本机' : `HTTP ${status}`)
  }
}

export interface RemoteFileOptions {
  url: string
  size: number
  name: string
  type: string
  format: 'epub' | 'pdf'
  /** Bytes received so far, over all requests. */
  onProgress?: (received: number) => void
}

export class RemoteFile {
  readonly size: number
  readonly name: string
  readonly type: string
  readonly chunkSize: number
  /** Set when the whole file is here (small file, or no Range support). */
  whole: Blob | null = null

  private chunks = new Map<number, Uint8Array>()
  private inflight = new Map<number, Promise<Uint8Array>>()
  private ctl = new AbortController()
  private received = 0
  private running = 0
  private readonly parallel = maxParallel()
  private waiting: (() => void)[] = []
  private wholeP: Promise<void> | null = null

  constructor(private opts: RemoteFileOptions) {
    this.size = opts.size
    this.name = opts.name
    this.type = opts.type
    this.chunkSize = TUNING[opts.format].chunk
  }

  /** Loads both ends of the file (zip directory / PDF xref sit at the end), or all of it. */
  async open(): Promise<void> {
    if (this.size <= SMALL_FILE) {
      await this.downloadWhole()
      return
    }
    const last = Math.floor((this.size - 1) / this.chunkSize)
    try {
      await Promise.all([this.load(last - EDGE / this.chunkSize, last), this.load(0, EDGE / this.chunkSize - 1)])
    } catch (e) {
      if (this.ctl.signal.aborted || e instanceof HttpError) throw e
      // Ranges that do not add up (rewritten by a proxy): one plain download still works.
      await this.downloadWhole()
    }
  }

  abort() {
    this.ctl.abort()
    this.chunks.clear()
  }

  slice(start = 0, end = this.size) {
    return { size: Math.max(0, end - start), arrayBuffer: () => this.read(start, end) }
  }

  /** A fresh copy of bytes [start, end). */
  async read(start: number, end: number): Promise<ArrayBuffer> {
    start = Math.max(0, start)
    end = Math.min(this.size, end)
    if (end <= start) return new ArrayBuffer(0)
    if (this.whole) return this.whole.slice(start, end).arrayBuffer()
    const first = Math.floor(start / this.chunkSize)
    const parts = await this.load(first, Math.floor((end - 1) / this.chunkSize))
    const out = new Uint8Array(end - start)
    parts.forEach((part, k) => {
      const at = (first + k) * this.chunkSize
      const from = Math.max(start, at)
      const to = Math.min(end, at + part.length)
      if (to > from) out.set(part.subarray(from - at, to - at), from - start)
    })
    return out.buffer
  }

  private has(i: number) {
    return this.chunks.has(i) || this.inflight.has(i)
  }

  /** Chunks first..last, requesting the missing ones (neighbours share one request). */
  private load(first: number, last: number): Promise<Uint8Array[]> {
    const { chunk, minFetch, maxAhead } = TUNING[this.opts.format]
    const end = Math.floor((this.size - 1) / chunk)
    let miss = first
    while (miss <= last && this.has(miss)) miss++
    if (miss <= last) {
      // Reading on from what is already here: fetch as much again, up to maxAhead.
      let run = 0
      while (run < maxAhead / chunk && miss - run > 0 && this.has(miss - run - 1)) run++
      const to = Math.min(end, Math.max(last, miss + minFetch / chunk - 1, miss + run))
      for (let i = miss; i <= to; i++) {
        if (this.has(i)) continue
        let j = i
        while (j < to && !this.has(j + 1)) j++
        this.request(i, j)
        i = j
      }
    }
    const out: Promise<Uint8Array>[] = []
    for (let i = first; i <= last; i++) {
      const hit = this.chunks.get(i)
      if (hit) {
        this.chunks.delete(i)
        this.chunks.set(i, hit)
      }
      out.push(hit ? Promise.resolve(hit) : this.inflight.get(i)!)
    }
    return Promise.all(out)
  }

  private request(first: number, last: number) {
    const size = this.chunkSize
    const start = first * size
    const got = this.fetchRange(start, Math.min(this.size, (last + 1) * size))
    for (let i = first; i <= last; i++) {
      const p = got.then((buf) => {
        // Copied, so dropping one chunk frees it.
        const part = buf.slice(i * size - start, (i + 1) * size - start)
        this.inflight.delete(i)
        this.chunks.set(i, part)
        this.trim()
        return part
      })
      p.catch(() => this.inflight.delete(i))
      this.inflight.set(i, p)
    }
  }

  private trim() {
    const max = CACHE_BYTES / this.chunkSize
    for (const k of this.chunks.keys()) {
      if (this.chunks.size <= max) break
      this.chunks.delete(k)
    }
  }

  private async fetchRange(start: number, end: number): Promise<Uint8Array> {
    if (this.running >= this.parallel) await new Promise<void>((res) => this.waiting.push(res))
    else this.running++
    try {
      for (let attempt = 0; ; attempt++) {
        try {
          return await this.fetchOnce(start, end)
        } catch (e) {
          const retry = e instanceof HttpError ? e.status >= 500 : e instanceof TypeError
          if (!retry || attempt >= 2 || this.ctl.signal.aborted) throw e
          await new Promise((res) => setTimeout(res, 400 * 3 ** attempt))
        }
      }
    } finally {
      // Newest first: the page just turned to goes before background reads. The slot is handed over.
      const next = this.waiting.pop()
      if (next) next()
      else this.running--
    }
  }

  private async fetchOnce(start: number, end: number): Promise<Uint8Array> {
    this.ctl.signal.throwIfAborted()
    if (this.whole) return new Uint8Array(await this.whole.slice(start, end).arrayBuffer())
    // no-store: the HTTP cache lets only one request per URL run at a time, which would make these
    // wait for each other.
    const res = await fetch(this.opts.url, { headers: { Range: `bytes=${start}-${end - 1}` }, cache: 'no-store', signal: this.ctl.signal })
    if (!res.ok) {
      void res.body?.cancel()
      throw new HttpError(res.status)
    }
    if (res.status !== 206) {
      // Range ignored: get the file once, in a plain request the browser can cache.
      void res.body?.cancel()
      await (this.wholeP ??= this.downloadWhole())
      return new Uint8Array(await this.whole!.slice(start, end).arrayBuffer())
    }
    const range = /^bytes (\d+)-\d+\/(\d+|\*)$/.exec(res.headers.get('Content-Range') || '')
    const buf = new Uint8Array(await (await this.receive(res)).arrayBuffer())
    if ((range && (Number(range[1]) !== start || (range[2] !== '*' && Number(range[2]) !== this.size))) || buf.length !== end - start) {
      throw new Error('分段读取的内容不完整')
    }
    return buf
  }

  private setWhole(b: Blob) {
    if (b.size !== this.size && this.size > 0) throw new Error('书籍文件下载不完整')
    this.whole = b
    this.chunks.clear()
  }

  private async downloadWhole() {
    const res = await fetch(this.opts.url, { signal: this.ctl.signal })
    if (!res.ok) throw new HttpError(res.status)
    this.received = 0
    this.setWhole(await this.receive(res))
  }

  private async receive(res: Response): Promise<Blob> {
    if (!res.body) return res.blob()
    const parts: Uint8Array<ArrayBuffer>[] = []
    const reader = res.body.getReader()
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      parts.push(value)
      this.received += value.length
      this.opts.onProgress?.(this.received)
    }
    return new Blob(parts, { type: this.type })
  }
}
