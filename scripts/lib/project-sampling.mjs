/** 项目联验共用独立空工作台。只允许调用临时进程公开的接口，退出时回收本轮子进程及其临时目录。 */
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import { createReadStream } from 'node:fs'
import { mkdtemp, rm } from 'node:fs/promises'
import { arch, cpus, platform, release, tmpdir, totalmem } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './e2e-harness.mjs'

/** 接收 api（临时宿主的请求函数）、method 和 path（公开操作与路径）、body（可选请求体）。
 * 返回成功的 JSON，非预期状态立即中止建库。固定错误说明不带服务响应、令牌、标识或路径。 */
export async function request(api, method, path, body) {
  const { status, json } = await api(method, path, body)
  if (status < 200 || status >= 300) throw new Error('临时工作台请求失败，状态码 ' + status)
  return json
}

/** 接收 hour（数值，临时宿主目标小时，默认早上八点），返回当前处于该小时的整点时区，无异常。
 * 只影响临时宿主，避免深夜运行时没有空档，也允许多端演练避开早晨自动生成日计划的时段。
 * IANA 的 Etc/GMT 跟随 POSIX，正号表示西区。保持真实时钟，浏览器仍使用本机时区。 */
export function morning(hour = 8) {
  const west = (new Date().getUTCHours() - hour + 36) % 24 - 12
  return west === 0 ? 'UTC' : 'Etc/GMT' + (west > 0 ? '+' : '') + west
}

/** 接收 api（临时工作台请求函数），确保项目功能可用并返回公开路径前缀。检测到已有项目即中止，避免混入真实数据。 */
export async function emptyWorkspace(api) {
  const features = await request(api, 'GET', '/api/features')
  const projects = features.find(item => item.id === 'projects')
  if (projects && !projects.enabled) await request(api, 'PUT', '/api/features/projects', { enabled: true })
  const base = '/api/projects-hub/'
  const initial = await request(api, 'GET', base + 'list-page?view=summary')
  if (initial.items.length || initial.next) throw new Error('临时工作台包含已有项目，已停止')
  return base
}

/** 接收 binary（验收二进制文件路径），返回用于比较前后两次构建的内容指纹，读取失败抛错。
 * 流式读取避免一次加载整个可执行文件，指纹归档不含开发机路径。 */
export async function fingerprint(binary) {
  const hash = createHash('sha256')
  for await (const chunk of createReadStream(binary)) hash.update(chunk)
  return hash.digest('hex')
}

/** 接收 child（本次创建的子进程），等待其退出，无业务返回值。超过宽限期才终止该子进程，退出失败抛错。
 * 必须先停止浏览器与宿主再回收临时目录，避免后台写入和下轮采样相互干扰。 */
export async function stop(child) {
  if (child.exitCode !== null || child.signalCode !== null) return
  const done = once(child, 'exit')
  child.kill('SIGTERM')
  // 定时器回调无参数、无返回值，进程已退出时由运行时忽略信号。
  const timer = setTimeout(() => child.kill('SIGKILL'), 3000)
  try { await done } finally { clearTimeout(timer) }
}

/** 接收 prepare（以请求函数和本轮临时目录建库的函数）和 collect（浏览器采样函数），无业务返回值。
 * 两个阶段独立计时，报告只包含脱敏环境、分布和各轮证据。未达标设置非零退出码，异常仍清理本次临时资源。 */
export async function runProjectSample(prepare, collect) {
  const count = Number(process.env.PROJECTS_SAMPLES || '100')
  if (!Number.isInteger(count) || count < 1 || count > 1000) throw new Error('采样次数必须为 1 到 1000 的整数')
  const binary = resolve(process.argv[2] || 'bin/dashbord')
  const build = await fingerprint(binary)
  const root = await mkdtemp(join(tmpdir(), 'projects-q69-'))
  const children = []
  let browser
  try {
    const app = await startDashbord(binary, join(root, 'data'), children)
    const started = performance.now()
    const { scope, dataset } = await prepare(app.api, root)
    const prepareMs = performance.now() - started
    const enabled = (await request(app.api, 'GET', '/api/features')).filter(item => item.enabled).map(item => item.id).sort()
    browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
    const { rounds, summary } = await collect(browser, app.base, scope, count)
    const cpu = cpus()
    const environment = {
      build, node: process.version, platform: platform(), release: release(), arch: arch(),
      cpu: cpu[0]?.model, cores: cpu.length, memory: totalmem(), enabled,
      viewport: [1440, 900], browser: rounds.find(row => row.browser)?.browser,
    }
    console.log(JSON.stringify({ version: 1, environment, dataset, prepareMs, requested: count, ...summary, rounds }))
    if (!summary.passed) process.exitCode = 1
  } finally {
    browser?.close()
    await Promise.all(children.reverse().map(stop))
    await rm(root, { recursive: true, force: true, maxRetries: 3 })
  }
}
