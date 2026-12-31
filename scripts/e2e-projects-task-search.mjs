#!/usr/bin/env node
/** Q17、Q19、Q69 通过公开接口建立独立样本，停机后再测重启宿主的任务关系检索。
 * 临时目录和原始观测仅用于本机验收，不接触日常工作台或同步服务。 */
import { mkdtemp, rm } from 'node:fs/promises'
import { arch, cpus, platform, release, tmpdir, totalmem } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { prepareBoard } from './lib/project-board-fixture.mjs'
import { fingerprint, request, stop } from './lib/project-sampling.mjs'
import { collectTaskSearch } from './lib/project-task-search.mjs'
import { collectTaskPicker } from './lib/project-task-picker.mjs'

const binary = resolve(process.argv[2] || 'bin/dashbord')
const count = Number(process.env.PROJECTS_SAMPLES || 100)
const picker = process.argv[3] === '--picker'
if (process.argv.length > 4 || (process.argv.length === 4 && !picker) || !Number.isSafeInteger(count) || count < 1 || count > 1000) {
  throw new Error('需要宿主路径，可追加 --picker，PROJECTS_SAMPLES 应在 1 至 1000 之间')
}
const build = await fingerprint(binary)
const root = await mkdtemp(join(tmpdir(), 'projects-task-search-'))
const data = join(root, 'data')
const children = []
let browser
try {
  const seed = await startDashbord(binary, data, children)
  const start = performance.now()
  const { scope, dataset } = await prepareBoard(seed.api)
  const prepareMs = performance.now() - start
  // 建库会临时保留大量待处理任务和内存。确认旧进程退出后才启动读请求，禁止两个宿主并发使用同一个库。
  await stop(children[0])
  const app = await startDashbord(binary, data, children)
  const features = await request(app.api, 'GET', '/api/features')
  const enabled = features.filter(item => item.enabled).map(item => item.id).sort()
  const cpu = cpus()
  const environment = { node: process.version, arch: arch(), platform: platform(), release: release(),
    cpu: cpu[0]?.model, cores: cpu.length, memory: totalmem(), enabled }
  const report = await collectTaskSearch(app, children[1], scope.project, count)
  // 接口资源计量结束后才启动浏览器，避免把页面的后台请求计入宿主的串行样本。
  if (picker) {
    browser = await startChrome(process.env.CHROME || 'google-chrome-stable', root, children)
    report.picker = await collectTaskPicker(app, browser, scope.project, count)
  }
  if (await fingerprint(binary) !== build) throw new Error('采样期间宿主版本发生变化')
  console.log(JSON.stringify({ version: 1, build, environment, dataset, prepareMs, count, ...report }))
  if (!report.complete || (picker && !report.picker.passed)) process.exitCode = 1
} finally {
  browser?.close()
  await Promise.all(children.map(stop))
  await rm(root, { recursive: true, force: true, maxRetries: 3 })
}
