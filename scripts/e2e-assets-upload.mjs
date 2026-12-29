/**
 * 素材中心上传回归。在临时工作台和本地模拟桶中运行，绝不访问用户的真实存储。
 * 先构建 bin/dashbord，再用 CHROME 指定浏览器路径并运行 node scripts/e2e-assets-upload.mjs。
 */
import assert from 'node:assert/strict'
import { once } from 'node:events'
import { mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'

const work = mkdtempSync(join(tmpdir(), 'dashbord-assets-upload-'))
const children = []
const uploaded = []
const image = readFileSync('web/public/icon-192.png')
const thumbnails = Promise.withResolvers()
const confirmLarge = Promise.withResolvers()
const largeSize = 16 * 1024 * 1024
let reads = 0
let waitingForConfirmation = false
let chrome

/**
 * 模拟可写但读取原图极慢的对象存储，确保上传在缩略图尚未完成时也能成功。
 * @param {import('node:http').IncomingMessage} req 工作台发来的列举、读取或写入请求。
 * @param {import('node:http').ServerResponse} res 模拟桶响应。
 * @returns {Promise<void>} 写入时收齐正文后确认，读取时等待上传完成再返回原图。
 * @throws 读取请求体失败会使测试失败。
 */
async function serveBucket(req, res) {
  if (req.method === 'PUT') {
    if (Number(req.headers['content-length']) === largeSize) {
      // 限制桶端读取速度，让工作台的网络写入跨越多次进度查询，随后单独阻塞确认响应。
      let received = 0
      for await (const chunk of req) {
        received += chunk.length
        await sleep(18)
      }
      assert.equal(received, largeSize)
      await confirmLarge.promise
      res.setHeader('ETag', '"large"')
      res.end()
      return
    }
    const chunks = []
    for await (const chunk of req) chunks.push(chunk)
    const body = Buffer.concat(chunks).toString()
    // 收完整个文件后不回确认，用于验证取消时能否让出队列给下一个文件。
    if (body === 'stall') {
      waitingForConfirmation = true
      return
    }
    uploaded.push(body)
    res.setHeader('ETag', '"uploaded"')
    res.end()
    return
  }
  if (req.url.includes('list-type=2')) {
    let xml = '<ListBucketResult><IsTruncated>false</IsTruncated>'
    for (let i = 0; i < 20; i++) {
      xml += `<Contents><Key>img/${i}.png</Key><LastModified>2026-01-01T00:00:00Z</LastModified><ETag>"img"</ETag><Size>1024</Size></Contents>`
    }
    res.end(xml + '</ListBucketResult>')
    return
  }
  // 暂缓返回原图，避免浏览器过早释放连接而掩盖上传饥饿问题。
  reads++
  await thumbnails.promise
  res.setHeader('Content-Type', 'image/png')
  res.end(image)
}

/**
 * 通过原生文件选择事件提交一批小文件，复用页面真实的上传和进度处理。
 * @param {object} tab 测试浏览器标签页。
 * @param {string[]} names 文件名（不含扩展名），兼作可校验的文件正文。
 * @returns {Promise<void>} 选择事件派发成功后完成，上传结果由调用方单独检查。
 * @throws 页面缺少文件输入框或未成功派发事件时，断言失败。
 */
async function selectFiles(tab, names) {
  assert.equal(await tab.eval(`{
    const input = document.querySelector('input[type=file][multiple]')
    const files = new DataTransfer()
    for (const name of ${JSON.stringify(names)}) files.items.add(new File([name], name + '.txt'))
    input.files = files.files
    input.dispatchEvent(new Event('change', { bubbles: true }))
  }`), true)
}

const bucket = createServer(serveBucket)
try {
  bucket.listen(0, '127.0.0.1')
  await once(bucket, 'listening')
  const { api, base } = await startDashbord(resolve('bin/dashbord'), join(work, 'data'), children)
  assert.equal((await api('PUT', '/api/features/assets', { enabled: true })).status, 200)
  const src = await api('POST', '/api/assets/sources', {
    name: '测试存储', kind: 's3', provider: 'kodo', path_style: true, is_default: true,
    endpoint: `http://127.0.0.1:${bucket.address().port}`, bucket: 'bucket', access_key: 'test', secret_key: 'test',
  })
  assert.equal(src.status, 201)
  assert.equal((await api('POST', `/api/assets/sources/${src.json.id}/scan`, {})).json.added, 20)
  chrome = await startChrome(process.env.CHROME || 'google-chrome-stable', work, children)
  const tab = await chrome.tab(base + '/#assets', { wait: 0 })
  // 等待实际的回源请求，再给浏览器一次排队机会，避免在素材列表加载前就选中文件。
  for (let i = 0; reads < 2 && i < 100; i++) await sleep(100)
  assert.ok(reads >= 2, '未触发并发缩略图加载')
  await sleep(500)
  await selectFiles(tab, ['first', 'second'])
  assert.equal(await tab.until("document.body.innerText.includes('全部已处理')", 6000), true, '慢缩略图阻塞了上传队列')
  assert.deepEqual(uploaded, ['first', 'second'])
  // 放开读取后，必须有超过首批并发数的图片真正解码成功，防止排队名额泄漏。
  thumbnails.resolve()
  assert.equal(await tab.until(`[...document.querySelectorAll('img[src*="/thumb"]')].filter(img => img.naturalWidth > 0).length >= 4`), true, '缩略图队列未继续加载')
  await selectFiles(tab, ['stall', 'next'])
  for (let i = 0; !waitingForConfirmation && i < 50; i++) await sleep(100)
  assert.ok(waitingForConfirmation, '模拟桶未收到待取消的文件')
  await tab.eval("document.querySelector('button[title=取消上传]').click()")
  assert.equal(await tab.until("document.body.innerText.includes('已取消') && document.body.innerText.includes('全部已处理')"), true, '取消后未恢复上传')
  assert.deepEqual(uploaded, ['first', 'second', 'next'])
  await tab.eval(`{
    const input = document.querySelector('input[type=file][multiple]')
    const files = new DataTransfer()
    files.items.add(new File([new Uint8Array(${largeSize})], 'large.txt'))
    input.files = files.files
    input.dispatchEvent(new Event('change', { bubbles: true }))
  }`)
  const percent = `Number(document.querySelector('[role=progressbar][aria-label="large.txt"]')?.getAttribute('aria-valuenow'))`
  assert.equal(await tab.until(`document.body.innerText.includes('发送到七牛云') && ${percent} > 0 && ${percent} < 98`), true, '未展示七牛实际发送进度')
  const first = await tab.eval(percent)
  assert.equal(await tab.until(`${percent} > ${first}`), true, '服务端传输进度未递增')
  assert.equal(await tab.until("document.body.innerText.includes('等待七牛云确认')", 8000), true, '缺少等待确认阶段')
  assert.equal(await tab.eval("document.body.innerText.includes('全部已处理') || document.body.innerText.includes('98%')"), false)
  confirmLarge.resolve()
  assert.equal(await tab.until("document.body.innerText.includes('全部已处理') && document.body.innerText.includes('16.0 MB · 完成')"), true, '存储确认后未完成')
  assert.deepEqual(chrome.errors, [])
  console.log('慢缩略图、取消后续传、16 MB 七牛模拟转存进度及确认阶段测试均通过')
} finally {
  confirmLarge.resolve()
  thumbnails.resolve()
  chrome?.close()
  bucket.close()
  bucket.closeAllConnections()
  for (const child of children) child.kill()
  // 等 Chrome 停止写入临时配置，避免清理目录与子进程竞争。
  await sleep(500)
  rmSync(work, { recursive: true, force: true, maxRetries: 5 })
}
