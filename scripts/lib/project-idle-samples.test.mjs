/** 空闲指标的合成样本只核对平台单位、时间窗与计算规则，不执行系统命令，也不充当真实测量结论。 */
import assert from 'node:assert/strict'
import test from 'node:test'
import { darwinUsage, linuxUsage, summarizeIdle } from './project-idle-samples.mjs'

/** 无参数或返回值。分钟、百分之一秒、内核时钟、子进程耗时或内存单位混淆时断言失败。 */
test('两种系统读取宿主本身的累计时间和常驻字节', () => {
  assert.deepEqual(darwinUsage('  1:02.34  8192\n'), { cpuMs: 62340, rssBytes: 8388608 })
  const fields = Array(22).fill('0')
  fields[0] = 'S'
  fields[11] = '40'
  fields[12] = '10'
  fields[13] = '8000'
  fields[21] = '2048'
  const stat = '42 (work ) bench) ' + fields.join(' ')
  assert.deepEqual(linuxUsage(stat, 250, 4096), { cpuMs: 200, rssBytes: 8388608 })
  assert.throws(() => linuxUsage(stat, 0, 4096))
  assert.throws(() => linuxUsage('42 (bad) S', 100, 4096))
  assert.throws(() => darwinUsage('1:02 8192'))
})

/** 无参数或返回值。错误计入起点前的工作量、简单平均不等时段、遗漏内存峰值或接受睡眠断档时断言失败。 */
test('空闲 CPU 以实际经过时间计算，异常时间窗禁止比较', () => {
  const samples = [
    { atMs: 10, cpuMs: 5000, rssBytes: 1024 },
    { atMs: 810, cpuMs: 5080, rssBytes: 4096 },
    { atMs: 2010, cpuMs: 5080, rssBytes: 2048 },
  ]
  assert.deepEqual(summarizeIdle(samples, 2), {
    elapsedMs: 2000, cpuMs: 80, meanCorePercent: 4,
    corePercent: { p50: 0, p95: 10, max: 10 }, rssBytes: { p50: 2048, p95: 4096, max: 4096 },
  })
  assert.throws(() => summarizeIdle(samples, 3))
  for (const patch of [{ cpuMs: 100 }, { atMs: 3000 }, { rssBytes: 0 }, { cpuMs: NaN }]) {
    assert.throws(() => summarizeIdle([samples[0], { ...samples[1], ...patch }, samples[2]], 2))
  }
})
