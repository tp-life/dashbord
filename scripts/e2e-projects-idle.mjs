#!/usr/bin/env node
/** Q69 使用两个独立临时工作台依次观测原版和待验版。宿主静置时无浏览器、接口探活或数据库读写探针。 */
import { mkdtemp, rm } from 'node:fs/promises'
import { arch, cpus, platform, release, tmpdir, totalmem } from 'node:os'
import { join, resolve } from 'node:path'
import { isDeepStrictEqual } from 'node:util'
import { sleep, startDashbord } from './lib/e2e-harness.mjs'
import { prepareComparison } from './lib/project-directory-comparison.mjs'
import { summarizeIdle, usageReader } from './lib/project-idle-samples.mjs'
import { fingerprint, request, stop } from './lib/project-sampling.mjs'

const warmupMs = 30000
const seconds = Number(process.env.PROJECTS_IDLE_SECONDS || 320)
if (process.argv.length !== 4 || !Number.isSafeInteger(seconds) || seconds < 120 || seconds > 3600) {
  throw new Error('请依次指定原版和待验版程序，静置窗口为 120 至 3600 秒')
}
const { read, units } = await usageReader()

/** 接收 child（本轮宿主子进程），返回在同一单调时钟下取得的原始读数。进程退出、读取过慢或计数不可用时停止采样。 */
async function observe(child) {
  const samples = []
  const start = performance.now()
  for (let index = 0; index <= seconds; index++) {
    // 按固定起点排程，避免启动系统命令的耗时逐轮累积。读取期间进程退出时不接纳复用进程号的读数。
    const delay = start + 1000 * index - performance.now()
    if (delay > 0) await sleep(delay)
    if (child.exitCode !== null || child.signalCode !== null) throw new Error('待测工作台意外退出')
    const before = performance.now()
    const counters = await read(child.pid)
    const after = performance.now()
    if (child.exitCode !== null || child.signalCode !== null || after - before > 250) throw new Error('无法确认该轮进程读数')
    samples.push({ atMs: (before + after) / 2 - start, ...counters })
  }
  return samples
}

/** 接收 binary（程序绝对路径）、build（文件摘要）和 baseline（是否原版），返回本轮环境、计数及汇总。
 * 使用共同目录样本并在对齐功能后重启，排除导入操作、建库期内存和启动时不同功能组合。失败也只回收本轮子进程和目录。 */
async function collect(binary, build, baseline) {
  const root = await mkdtemp(join(tmpdir(), 'projects-idle-'))
  const children = []
  try {
    const data = join(root, 'data')
    const seed = await startDashbord(binary, data, children)
    const { dataset, scope } = await prepareComparison(seed.api, root, baseline)
    const enabled = (await request(seed.api, 'GET', '/api/features')).filter(row => row.enabled).map(row => row.id).sort()
    await stop(children[0])
    const start = performance.now()
    const app = await startDashbord(binary, data, children)
    const readyMs = performance.now() - start
    const actual = (await request(app.api, 'GET', '/api/features')).filter(row => row.enabled).map(row => row.id).sort()
    const list = await request(app.api, 'GET', '/api/projects-hub')
    // 在静置前核对每个项目的身份和归档状态，阻止只剩相同总数的错误数据进入对照。
    const expected = new Set([...scope.live, ...scope.archived])
    const archived = new Set(scope.archived)
    if (!isDeepStrictEqual(enabled, actual) || !enabled.includes('projects') || list.length !== dataset.size ||
        list.some(row => !expected.delete(row.id) || scope.names[row.id] !== row.name || archived.has(row.id) !== !!row.archived) ||
        expected.size) throw new Error('重启后功能或项目范围不符')
    await sleep(warmupMs)
    const samples = await observe(children[1])
    if (await fingerprint(binary) !== build) throw new Error('采样期间程序文件发生变化')
    return { build, dataset, enabled, readyMs, samples, summary: summarizeIdle(samples, seconds) }
  } finally {
    await Promise.all(children.map(stop))
    await rm(root, { recursive: true, force: true, maxRetries: 3 })
  }
}

const previous = resolve(process.argv[2])
const current = resolve(process.argv[3])
const oldBuild = await fingerprint(previous)
const newBuild = await fingerprint(current)
if (oldBuild === newBuild) throw new Error('空闲对照要求两版不同的程序')
const cpu = cpus()
const environment = { node: process.version, arch: arch(), platform: platform(), release: release(),
  cpu: cpu[0]?.model, cores: cpu.length, memory: totalmem(), units }
const baseline = await collect(previous, oldBuild, true)
const candidate = await collect(current, newBuild, false)
if (!isDeepStrictEqual(baseline.dataset, candidate.dataset) || !isDeepStrictEqual(baseline.enabled, candidate.enabled)) {
  throw new Error('两次采样的项目分布或启用模块不一致')
}
// 差值用百分点和字节。基线可能没有跨过系统时钟最小刻度，不能用它作分母推断百分比改善。
const delta = { corePoints: candidate.summary.meanCorePercent - baseline.summary.meanCorePercent,
  peakRssBytes: candidate.summary.rssBytes.max - baseline.summary.rssBytes.max }
console.log(JSON.stringify({ version: 1, environment, warmupMs, seconds, baseline, candidate, delta }))
