/** 临时对象存储只实现联验需要的路径式 S3 操作。对象内容不解码、不落盘，随进程释放，不加入同步或备份。 */
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import { createServer } from 'node:http'

/** 接收 key（对象键字符串）和 item（内存中的对象及元数据），返回列表中的 XML 片段。只使用文本节点，无外部读写。 */
function entry(key, item) {
  const name = key.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
  return '<Contents><Key>' + name + '</Key><LastModified>' + item.time.toISOString() +
    '</LastModified><ETag>' + item.tag + '</ETag><Size>' + item.body.length + '</Size></Contents>'
}

/** 无参数，返回临时服务地址、累计写入计数函数和关闭方法。仅监听本机随机端口，启动失败抛错。
 * 两个宿主按脚本顺序访问同一桶。收齐请求后再一次替换对象，避免读到尚未传完的内容。 */
export async function openObjectStore() {
  const objects = new Map()
  let bytes = 0
  let puts = 0
  let requests = 0
  /** 接收 req（HTTP 请求流）和 res（响应流），异步响应路径式对象请求，无业务返回值。
   * 限制单次写入大小，拒绝未实现的操作和分页，避免不完整的对象集被当成真实备份。 */
  async function serve(req, res) {
    requests++
    const { pathname, searchParams } = new URL(req.url, 'http://127.0.0.1')
    if (pathname !== '/sample' && !pathname.startsWith('/sample/')) return res.writeHead(404).end()
    const key = decodeURIComponent(pathname.slice('/sample/'.length))
    if (!key && req.method === 'GET') {
      const prefix = searchParams.get('prefix') || ''
      const after = searchParams.get('start-after') || ''
      const keys = [...objects.keys()].filter(k => k.startsWith(prefix) && k > after).sort()
      if (searchParams.has('continuation-token') || keys.length > Number(searchParams.get('max-keys') ?? 1000)) {
        return res.writeHead(501).end()
      }
      const content = keys.map(k => entry(k, objects.get(k))).join('')
      return res.writeHead(200, { 'Content-Type': 'application/xml' })
        .end('<ListBucketResult><IsTruncated>false</IsTruncated>' + content + '</ListBucketResult>')
    }
    if (!key) return res.writeHead(405).end()
    if (req.method === 'PUT') {
      const parts = []
      let size = 0
      for await (const part of req) {
        size += part.length
        if (size > 32 * 1024 * 1024) return res.writeHead(413).end()
        parts.push(part)
      }
      // 宿主会主动用同一键探测条件创建。已接收的字节必须统计，拒绝时不能覆盖首份对象。
      // 检查和写入之间没有异步等待，因而同键竞争时最多有一份条件创建成功。
      bytes += size
      puts++
      if (req.headers['if-none-match'] === '*' && objects.has(key)) {
        return res.writeHead(412).end('<Error><Code>PreconditionFailed</Code></Error>')
      }
      const body = Buffer.concat(parts)
      const tag = '"' + createHash('sha256').update(body).digest('hex') + '"'
      objects.set(key, { time: new Date(), body, tag })
      return res.writeHead(200, { ETag: tag }).end()
    }
    if (req.method === 'DELETE') {
      objects.delete(key)
      return res.writeHead(204).end()
    }
    if (req.method !== 'GET' && req.method !== 'HEAD') return res.writeHead(405).end()
    const item = objects.get(key)
    if (!item) return res.writeHead(404).end('<Error><Code>NoSuchKey</Code></Error>')
    return res.writeHead(200, {
      ETag: item.tag, 'Last-Modified': item.time.toUTCString(), 'Content-Length': item.body.length,
    }).end(req.method === 'GET' ? item.body : undefined)
  }
  // 请求中断只终止该请求。错误响应不包含对象路径、请求头或正文。
  const server = createServer((req, res) => serve(req, res).catch(() => res.destroy()))
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  return {
    endpoint: 'http://127.0.0.1:' + server.address().port,
    /** 无参数，返回请求总数、累计 PUT 次数和正文实际字节数的快照，不重置计数，不抛错。 */
    stats: () => ({ requests, puts, bytes }),
    /** 无参数，异步等待监听停止并释放合成数据，无业务返回值。关闭异常向调用方抛出。 */
    async close() {
      const closed = once(server, 'close')
      server.close()
      server.closeAllConnections()
      await closed
      objects.clear()
    },
  }
}
