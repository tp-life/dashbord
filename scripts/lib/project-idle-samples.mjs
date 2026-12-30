/** 空闲对照只读取本次临时宿主自身的累计 CPU 和常驻内存。无需请求业务接口，避免探针唤醒被测服务。 */
import { execFile } from 'node:child_process'
import { readFile } from 'node:fs/promises'
import { promisify } from 'node:util'
import { ranks } from './project-distribution.mjs'

const execute = promisify(execFile)

/** 接收 line（macOS 的 ps 时间和常驻 KiB 文本），返回累计 CPU 毫秒与常驻字节数，格式异常即中止。
 * 保留百分之一秒精度。直接读瞬时百分比会混入建库时的历史负载。 */
export function darwinUsage(line) {
  const match = /^(?:(\d+):)?(\d+):([0-5]\d)\.(\d{2})\s+(\d+)$/.exec(line.trim())
  if (!match) throw new Error('无法解析宿主进程的时间与内存')
  const seconds = Number(match[1] || 0) * 3600 + Number(match[2]) * 60 + Number(match[3])
  return { cpuMs: seconds * 1000 + Number(match[4]) * 10, rssBytes: Number(match[5]) * 1024 }
}

/** 接收 stat（Linux 单进程 stat 原文）、ticks（每秒时钟数）与 page（每页字节数），返回同口径计数。
 * 进程名可以包含空格和右括号。从最后一个右括号后的状态字段起算，仅累加第 14、15 项，不含子进程时间。 */
export function linuxUsage(stat, ticks, page) {
  const end = stat.lastIndexOf(')')
  const fields = stat.slice(end + 1).trim().split(/\s+/)
  if (end < 0 || ![fields[11], fields[12], fields[21]].every(value => /^\d+$/.test(value)) ||
      ![ticks, page].every(value => Number.isSafeInteger(value) && value > 0)) throw new Error('宿主进程计数或单位不可用')
  return { cpuMs: (Number(fields[11]) + Number(fields[12])) * 1000 / ticks, rssBytes: Number(fields[21]) * page }
}

/** 无参数，返回当前系统的单进程读取函数和计量单位。系统不支持或时钟单位未知时抛错，不用整秒数据冒充低占用。 */
export async function usageReader() {
  if (process.platform === 'darwin') {
    /** 接收 pid（本轮子进程号），返回进程资源读数。查询超时或进程消失时抛错，不换进程重试。 */
    async function read(pid) {
      const { stdout } = await execute('/bin/ps', ['-p', String(pid), '-o', 'time=', '-o', 'rss='], {
        timeout: 2000, env: { ...process.env, LC_ALL: 'C' },
      })
      return darwinUsage(stdout)
    }
    return { read, units: { source: 'ps', tickMs: 10, rssUnit: 1024 } }
  }
  if (process.platform !== 'linux') throw new Error('空闲对照仅支持 macOS 和 Linux')
  const ticks = Number((await execute('getconf', ['CLK_TCK'], { timeout: 2000 })).stdout)
  const page = Number((await execute('getconf', ['PAGESIZE'], { timeout: 2000 })).stdout)
  /** 接收 pid（本轮子进程号），返回内核计数换算值。进程已经退出或不可读时抛错。 */
  async function read(pid) {
    return linuxUsage(await readFile('/proc/' + pid + '/stat', 'utf8'), ticks, page)
  }
  return { read, units: { source: 'proc', tickMs: 1000 / ticks, rssUnit: page } }
}

/** 接收 samples（含起点的逐秒快照数组）及 seconds（计划观测秒数），返回单核占用百分比、逐段分布和常驻内存分布。
 * 均值按实际经过时间计算，不能平均各段百分比。过长的间隔可能包含睡眠，缺测、时间倒退和不完整窗口均拒绝对照。 */
export function summarizeIdle(samples, seconds) {
  if (!Number.isSafeInteger(seconds) || seconds < 1 || samples.length !== seconds + 1) throw new Error('空闲样本数量不符')
  const cpu = []
  const rss = []
  for (const [index, row] of samples.entries()) {
    if (![row.atMs, row.cpuMs].every(value => Number.isFinite(value) && value >= 0) ||
        !Number.isSafeInteger(row.rssBytes) || row.rssBytes <= 0) throw new Error('空闲计数无效')
    rss.push(row.rssBytes)
    if (index === 0) continue
    const previous = samples[index - 1]
    const elapsed = row.atMs - previous.atMs
    if (elapsed < 500 || elapsed > 1500 || row.cpuMs < previous.cpuMs) throw new Error('空闲采样间隔或累计时间异常')
    cpu.push(100 * (row.cpuMs - previous.cpuMs) / elapsed)
  }
  const elapsedMs = samples.at(-1).atMs - samples[0].atMs
  if (Math.abs(elapsedMs - seconds * 1000) > 500) throw new Error('空闲测量窗口长度不符')
  const cpuMs = samples.at(-1).cpuMs - samples[0].cpuMs
  return { elapsedMs, cpuMs, meanCorePercent: 100 * cpuMs / elapsedMs, corePercent: ranks(cpu), rssBytes: ranks(rss) }
}
