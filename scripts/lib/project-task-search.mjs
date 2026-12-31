/** Q17、Q19、Q69 任务抽屉的只读搜索采样。只用十万任务合成库，报告不包含任务标识、查询词或正文。
 * 计时包括回环请求、读取和 JSON 解析，不包含浏览器防抖、绘制或样本校验。原始读数仅留在本机，不进入同步或备份。 */
import { isDeepStrictEqual } from 'node:util'
import { boardTaskFields, groupSize } from './project-board-fixture.mjs'
import { distribution, ranks } from './project-distribution.mjs'
import { usageReader } from './project-idle-samples.mjs'
import { request } from './project-sampling.mjs'

// 使用固定序号选取末尾任务。跨项目任务的编号会重复，必须同时核对项目和标题。
// 先覆盖常用首屏，再区分精确编号、仅一个远端项目命中的子串和全库无匹配。
const scenarios = [
  ['parentFirst', 'parents', 'q69-'],
  ['parentNumber', 'parents', '#10000'],
  ['parentEmpty', 'parents', 'q69-none'],
  ['dependencyFirst', 'prerequisites', 'q69-'],
  ['dependencyNumber', 'prerequisites', '#10000'],
  ['dependencySparse', 'prerequisites', 'q69-9990090'],
  ['dependencyEmpty', 'prerequisites', 'q69-none'],
]

/** 接收 row（合成前置任务摘要对象），按项目名反推样本序号，返回候选项的归属、标题和状态是否一致。
 * 缺少项目名、编号不在样本内或回显了其他项目的同号任务时返回假，不依赖随机生成的标识。 */
function matchesFixture(row) {
  const match = /^看板样本 q69-(\d{4})$/.exec(row.project_name)
  if (!match) return false
  const group = Number(match[1])
  if (group >= 1000 || !Number.isInteger(row.number) || row.number < 1 || row.number > groupSize(group)) return false
  const task = boardTaskFields(group, row.number)
  return task.title === row.title && task.status === row.status
}

/** 接收 name（场景名字符串）、page（接口候选页对象）、self 与 last（万卡项目首尾任务标识字符串）。
 * 返回当前页是否匹配固定分布。首屏必须带游标，稀疏及空结果不能带游标。拒绝用空页或自身冒充有效命中。 */
function validPage(name, page, self, last) {
  const rows = page?.items
  if (!Array.isArray(rows) || rows.some(row => !row?.id || row.id === self || row.unavailable) ||
      new Set(rows.map(row => row.id)).size !== rows.length) return false
  if (name.startsWith('dependency') && !rows.every(matchesFixture)) return false
  if (name === 'parentFirst') {
    // 任务一是当前编辑项，首个已有父级的子项编号是 98，因此本页应严格为 2 至 51。
    return rows.length === 50 && page.next === 51 &&
      rows.every((row, i) => row.number === i + 2 && row.title === '任务 q69-' + row.number)
  }
  if (name === 'dependencyFirst') {
    // 前置页按全局稳定标识排序，随机标识下不能假定第一个项目或任务编号。
    return rows.length === 50 && page.next === rows.at(-1).id &&
      rows.every((row, i) => !i || row.id > rows[i - 1].id)
  }
  if (page.next !== undefined) return false
  if (name.endsWith('Empty')) return rows.length === 0
  if (rows.length !== 1) return false
  const row = rows[0]
  if (name === 'dependencySparse') {
    return row.project_name === '看板样本 q69-0999' && row.number === 90 && row.title === '任务 q69-9990090'
  }
  return row.id === last && row.number === 10000 && row.title === '任务 q69-10000' &&
    (name === 'parentNumber' || row.project_name === '看板样本 q69-0000')
}

/** 接收 url（回环接口地址字符串）与 body（已编码的只读查询字符串）。返回耗时、解码后字节数和供核对的候选页。
 * 超时、非成功响应和无效 JSON 单列，绝不重发同一轮请求，也不将错误响应正文带入报告。 */
async function measure(url, body) {
  const signal = AbortSignal.timeout(5000)
  const start = performance.now()
  try {
    const response = await fetch(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body, signal })
    const raw = await response.arrayBuffer()
    if (!response.ok) return { failure: 'http' }
    const page = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(raw))
    return { ms: performance.now() - start, bytes: raw.byteLength, page }
  } catch {
    return { failure: signal.aborted ? 'timeout' : 'response' }
  }
}

/** 接收 app（独立工作台）、child（该宿主子进程）、project（万卡项目标识字符串）和 count（每场景正式轮数）。
 * 返回脱敏逐轮记录及最近秩汇总。计划缺失、进程退出或资源计数不可用时抛错。三轮预热单列，防止缓存掩盖首次查询。
 * 全部请求串行，轮间读取宿主累计 CPU 和常驻内存，不在计时区间内调用系统工具。 */
export async function collectTaskSearch(app, child, project, count) {
  if (!Number.isSafeInteger(count) || count < 1 || count > 1000) throw new Error('每组采样次数应在 1 至 1000 之间')
  const path = '/api/projects-hub/' + encodeURIComponent(project) + '/plan'
  const plan = await request(app.api, 'GET', path)
  const self = plan.tasks.find(row => row.number === 1)?.id
  const last = plan.tasks.find(row => row.number === 10000)?.id
  if (!self || !last || self === last || plan.tasks.length !== 10000) throw new Error('目标计划与万卡样本不符')
  const { read, units } = await usageReader()
  const reference = new Map()
  const rounds = []
  const resources = []
  const started = performance.now()
  for (let index = 0; index <= count + 3; index++) {
    const counters = await read(child.pid)
    if (child.exitCode !== null || child.signalCode !== null) throw new Error('采样期间宿主退出')
    resources.push({ atMs: performance.now() - started, ...counters })
    if (index === count + 3) break
    for (const [name, endpoint, query] of scenarios) {
      const body = endpoint === 'parents' ? { self, query, after: 0 } : { mode: 'search', self, query }
      const { page, ...sample } = await measure(app.base + path + '/' + endpoint, JSON.stringify(body))
      // 同一临时库没有其他写入者。既校验场景的初次结果，也检查后续命中及游标是否完整一致。
      if (!sample.failure) {
        if (!validPage(name, page, self, last) || (reference.has(name) && !isDeepStrictEqual(reference.get(name), page))) {
          sample.failure = 'mismatch'
        } else if (!reference.has(name)) reference.set(name, page)
      }
      rounds.push({ name, phase: index < 3 ? 'preheat' : 'sample', ...sample })
    }
  }
  const summary = {}
  for (const [name] of scenarios) {
    const samples = rounds.filter(row => row.name === name && row.phase === 'sample')
    summary[name] = { elapsedMs: distribution(samples), bytes: ranks(samples.filter(row => !row.failure).map(row => row.bytes)) }
  }
  const elapsedMs = resources.at(-1).atMs - resources[0].atMs
  const cpuMs = resources.at(-1).cpuMs - resources[0].cpuMs
  const usage = { units, elapsedMs, cpuMs, rssBytes: ranks(resources.map(row => row.rssBytes)), resources }
  return { rounds, summary, usage, complete: count >= 100 && rounds.every(row => !row.failure) }
}
