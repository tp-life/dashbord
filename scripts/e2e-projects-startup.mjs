#!/usr/bin/env node
/** Q69 千项目冷启动对照。两个程序各用独立临时工作台，每轮重启宿主并启动全新浏览器。
 * 不访问真实工作台。进程计数、采样报告与测试目录均为临时运行数据，不新增同步或备份实体。 */
import { mkdtemp, rm } from 'node:fs/promises'
import { arch, cpus, platform, release, tmpdir, totalmem } from 'node:os'
import { join, resolve } from 'node:path'
import { isDeepStrictEqual } from 'node:util'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { fingerprint, request, stop } from './lib/project-sampling.mjs'
import { prepareComparison } from './lib/project-directory-comparison.mjs'
import { measureDirectory } from './lib/project-directory-browser.mjs'
import { usageReader } from './lib/project-idle-samples.mjs'
import { startupTimes, summarizeStartup } from './lib/project-startup-samples.mjs'

/** 接收 api（临时工作台的请求函数），返回排序后的模块标识数组，读取失败抛错。用于排除功能组合变化。 */
async function features(api) {
  return (await request(api, 'GET', '/api/features')).filter(row => row.enabled).map(row => row.id).sort()
}

/** 接收 root（隔离目录路径）、binary（可执行路径）和 baseline（是否旧版），返回已停机样本、匿名环境与轮次容器。
 * 建库仅走公开接口。样本数量或版本不符立即退出，首轮启动才开始计时，禁止复用建库进程。 */
async function prepare(root, binary, baseline) {
  const build = await fingerprint(binary)
  const work = await mkdtemp(join(root, 'workspace-'))
  const data = join(work, 'data')
  const children = []
  try {
    const app = await startDashbord(binary, data, children)
    // 有些旧程序只嵌入接口。先确认存在页面入口，避免把前端缺失误记为冷启动耗时超限。
    const entry = await app.api('GET', '/')
    if (entry.status !== 200 || !/<script\b/i.test(entry.text)) throw new Error('请提供嵌入生产前端的工作台')
    const { scope, dataset } = await prepareComparison(app.api, work, baseline)
    const before = '(' + measureDirectory.toString() + ')(' + JSON.stringify({ ...scope, startupOnly: true }) + ')'
    return { build, binary, baseline, data, before, dataset, enabled: await features(app.api), rounds: [] }
  } finally {
    await Promise.all(children.map(stop))
  }
}

/** 接收 root（临时路径）、sample（单版本工作台与探针配置）和 read（按进程号读取计数的函数）。
 * 返回一次冷启动的脱敏观测或失败阶段。两进程并发启动，等待两者落定后再清理，避免失败分支遗留子进程。 */
async function observe(root, sample, read) {
  const profile = await mkdtemp(join(root, 'browser-'))
  const hosts = [], browsers = []
  let browser
  let stage = 'launch'
  try {
    const start = performance.now()
    const timing = { origin: performance.timeOrigin + start }
    const [server, client] = await Promise.allSettled([
      startDashbord(sample.binary, sample.data, hosts).then(app => {
        timing.hostMs = performance.now() - start
        return app
      }),
      startChrome(process.env.CHROME || 'google-chrome-stable', profile, browsers).then(chrome => {
        timing.chromeMs = performance.now() - start
        return chrome
      }),
    ])
    browser = client.value
    if (client.status !== 'fulfilled' || server.status !== 'fulfilled') return { failure: 'launch' }
    const app = server.value
    stage = 'navigation'
    const tab = await browser.tab(app.base + '/#projects/all', { before: sample.before, wait: 0 })
    const page = await tab.until('window.__directorySample', 16000)
    timing.receivedMs = performance.now() - start
    if (!page || page.ready?.failure === 'timeout' || page.directory?.failure === 'timeout') return { failure: 'timeout' }
    stage = 'measure'
    const times = startupTimes(timing, page, sample.baseline)
    // 收到首屏与完整目录证据后再读宿主资源，避免功能核对请求影响读数。常驻内存为单点值，不当作进程峰值。
    const { rssBytes, cpuMs } = await read(hosts[0].pid)
    stage = 'environment'
    if (!isDeepStrictEqual(await features(app.api), sample.enabled) || browser.errors.length ||
        hosts[0].exitCode !== null || hosts[0].signalCode !== null) return { failure: stage }
    return { ...times, rssBytes, cpuMs, browser: page.browser }
  } catch {
    // 不记录异常正文，防止把调试地址、临时文件名或响应数据带入可共享的报告。
    return { failure: stage }
  } finally {
    browser?.close()
    await Promise.all([...browsers, ...hosts].map(stop))
    await rm(profile, { recursive: true, force: true, maxRetries: 3 })
  }
}

/** 接收 previous 和 current（新旧程序的绝对路径，旧版在前）、count（每版本启动次数整数），返回匿名对照报告。
 * 两版串行，奇偶轮交换先后以减小时间偏差。失败不重试，保留该轮记录和后续缺测数，构建改变则拒绝对照。 */
async function compare(previous, current, count) {
  const { read, units } = await usageReader()
  const root = await mkdtemp(join(tmpdir(), 'projects-startup-'))
  try {
    const old = await prepare(root, previous, true)
    const next = await prepare(root, current, false)
    if (old.build === next.build || !isDeepStrictEqual(old.dataset, next.dataset) || !isDeepStrictEqual(old.enabled, next.enabled)) {
      throw new Error('冷启动版本或样本不具备对照条件')
    }
    let browser
    sampling: for (let i = 0; i < count; i++) {
      for (const sample of i % 2 ? [next, old] : [old, next]) {
        const row = await observe(root, sample, read)
        if (!row.failure && browser && row.browser !== browser) row.failure = 'browser'
        browser ??= row.browser
        sample.rounds.push(row)
        if (row.failure) break sampling
      }
    }
    const cpu = cpus()
    const environment = { node: process.version, platform: platform(), release: release(), arch: arch(), browser,
      cpu: cpu[0]?.model, cores: cpu.length, memory: totalmem(), enabled: old.enabled, viewport: [1440, 900], units }
    const report = { version: 1, requested: count, environment, dataset: old.dataset }
    for (const sample of [old, next]) {
      const { binary, build, rounds } = sample
      if (await fingerprint(binary) !== build) throw new Error('采样期间程序发生变化')
      report[sample.baseline ? 'baseline' : 'current'] = { build, rounds, ...summarizeStartup(rounds, count) }
    }
    return report
  } finally {
    await rm(root, { recursive: true, force: true, maxRetries: 3 })
  }
}

const count = Number(process.env.PROJECTS_SAMPLES ?? '100')
if (!Number.isSafeInteger(count) || count < 1 || count > 1000 || process.argv.length !== 4) {
  throw new Error('请提供旧版和新版工作台路径，每版采样次数须为 1 至 1000 的整数')
}
const report = await compare(resolve(process.argv[2]), resolve(process.argv[3]), count)
console.log(JSON.stringify(report))
if (!report.baseline.complete || !report.current.complete) process.exitCode = 1
