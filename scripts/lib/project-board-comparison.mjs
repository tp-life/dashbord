/** 看板跨版本采样只在空白临时工作台造数。原版没有子任务和依赖，单独用共同字段验证升级后同一组卡片。 */
import { cp, mkdtemp, rm } from 'node:fs/promises'
import { arch, cpus, platform, release, tmpdir, totalmem } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './e2e-harness.mjs'
import { groupSize, boardTaskFields } from './project-board-fixture.mjs'
import { boardSampleIssue, summarizeBoard } from './project-board-samples.mjs'
import { alignDirectoryFeatures } from './project-directory-comparison.mjs'
import { fingerprint, request, stop } from './project-sampling.mjs'

const hub = '/api/projects-hub'
export const sharedBoard = { seed: 'projects-board-shared-v1', projects: 1000, tasks: 100000,
  board: 10000, columns: { todo: 8000, doing: 1000, done: 1000 }, children: 0, dependencies: 0 }

/** 接收 api（临时旧版宿主请求函数），返回目标项目标识和按任务编号排列的标识数组。建库或回执错误立即停止。
 * 两版都从停机后的这一份合成工作台复制。采用未克隆引用，排除工作树刷新和本机路径差异，无账号或远端操作。 */
export async function seedLegacyBoard(api) {
  const initial = await request(api, 'GET', hub)
  const page = await api('GET', hub + '/list-page?view=summary')
  if (!Array.isArray(initial) || initial.length || ![404, 405].includes(page.status)) throw new Error('需要独立的原版空库')
  const items = []
  for (let i = 0; i < sharedBoard.projects; i++) {
    const name = 'q69-board-' + String(i).padStart(4, '0')
    items.push({ name, repo_url: 'https://example.invalid/team/' + name + '.git' })
  }
  const response = await request(api, 'POST', hub + '/remote/import', { mode: 'reference', items })
  if (response.mode !== 'reference' || response.results?.length !== items.length) throw new Error('旧版未完成引用登记')
  const projects = new Set()
  const tasks = new Set()
  const ids = []
  for (const [group, receipt] of response.results.entries()) {
    const row = receipt.project
    if (receipt.error || receipt.existed || !row?.id || projects.has(row.id) || row.name !== items[group].name ||
        row.local_dir || row.repo_remote !== items[group].repo_url) throw new Error('引用样本与预期不符')
    projects.add(row.id)
    const path = hub + '/' + encodeURIComponent(row.id) + '/tasks'
    // 逐项提交保持编号和列序确定，失败不重试，避免旧版没有操作号时重复创建。只交付共同支持的字段。
    for (let number = 1; number <= groupSize(group); number++) {
      const fields = boardTaskFields(group, number)
      const saved = await request(api, 'POST', path, fields)
      if (!saved.id || tasks.has(saved.id) || saved.project_id !== row.id || saved.number !== number ||
          saved.title !== fields.title || saved.status !== fields.status || saved.priority !== fields.priority) throw new Error('旧版任务样本不完整')
      tasks.add(saved.id)
      if (!group) ids.push(saved.id)
    }
  }
  if (tasks.size !== sharedBoard.tasks || ids.length !== sharedBoard.board) throw new Error('任务样本规模不符')
  return { project: response.results[0].project.id, ids }
}

/** 接收 api（副本的请求函数）、scope（建库身份）和 baseline（是否为原版）。回读核对两版初始顺序，无返回值。
 * 升级不回填旧卡列标识，默认看板沿用状态分列。若存在显式列则必须与预设一致，避免以迁移后的错列数据做基准。 */
export async function checkSharedBoard(api, scope, baseline) {
  const page = await api('GET', hub + '/list-page?view=summary')
  if (baseline ? ![404, 405].includes(page.status) : page.status !== 200) throw new Error('看板构建代际不符')
  const list = await request(api, 'GET', hub)
  if (list.length !== sharedBoard.projects || !list.some(row => row.id === scope.project)) throw new Error('看板项目缺失')
  const { tasks } = await request(api, 'GET', hub + '/' + encodeURIComponent(scope.project) + '/plan')
  if (tasks.length !== sharedBoard.board) throw new Error('目标看板任务数不符')
  const counts = { todo: 0, doing: 0, done: 0 }
  tasks.sort((left, right) => left.number - right.number)
  for (const [index, task] of tasks.entries()) {
    const expected = boardTaskFields(0, index + 1)
    if (task.id !== scope.ids[index] || task.project_id !== scope.project || task.number !== index + 1 ||
        task.title !== expected.title || task.status !== expected.status || (task.column_id && task.column_id !== task.status) ||
        task.sort_order !== counts[task.status] + 1) throw new Error('初始卡片身份、列或位置变化')
    counts[task.status]++
  }
  for (const key of Object.keys(counts)) {
    if (counts[key] !== sharedBoard.columns[key]) throw new Error('初始列长不符')
  }
}

/** 接收 root（临时根目录）、binary（程序路径）、scope（旧库样本身份）、baseline（原版标志）、count（轮数）和 collect（采样函数）。
 * 返回各轮证据和当前构建的预算判断。只复制已停机的临时宿主，启动、迁移或采样失败都要释放进程。 */
export async function collectBoardBuild(root, binary, scope, baseline, count, collect) {
  const work = await mkdtemp(join(root, 'copy-'))
  const children = []
  let browser
  try {
    const data = join(work, 'data')
    await cp(join(root, 'seed'), data, { recursive: true, errorOnExist: true, force: false })
    const { api, base } = await startDashbord(binary, data, children)
    await alignDirectoryFeatures(api)
    await checkSharedBoard(api, scope, baseline)
    const enabled = (await request(api, 'GET', '/api/features')).filter(item => item.enabled).map(item => item.id).sort()
    browser = await startChrome(process.env.CHROME || 'google-chrome-stable', work, children)
    const pair = { baseline, ids: scope.ids.slice(0, 3) }
    const { rounds, summary } = await collect(browser, base, { project: scope.project, pair }, count)
    return { enabled, rounds, summary }
  } finally {
    browser?.close()
    await Promise.all(children.reverse().map(stop))
    await rm(work, { recursive: true, force: true, maxRetries: 3 })
  }
}

/** 接收 baseline、candidate（两版浏览器轮次及功能组合）和 count（各自计划采样次数），返回对照证据是否完整。
 * 原版可能超过预算，但身份错位、页面错误、样本不足等均不能作为有效基准。缺失证据只判定失败，保留原始轮次。 */
function comparable(baseline, candidate, count) {
  const browser = baseline.rounds[0]?.browser
  if (!browser || !Number.isInteger(count) || count < 100 || !baseline.enabled.includes('projects') ||
      JSON.stringify(baseline.enabled) !== JSON.stringify(candidate.enabled)) return false
  for (const result of [baseline, candidate]) {
    if (result.rounds.length !== count + 3) return false
    for (const [index, row] of result.rounds.entries()) {
      // 预热不计入分位数，但同样需要完整的计时、帧观测与回读证据，防止首轮页面错误被后续成功掩盖。
      if (row.phase !== (index < 3 ? 'preheat' : 'sample') || row.scenario !== 'commit' || row.browser !== browser ||
          boardSampleIssue(row, false) ||
          !Number.isSafeInteger(row.requestBytes) || row.requestBytes <= 0) return false
    }
  }
  return true
}

/** 接收两版程序摘要（字符串）、建库毫秒数、正式轮数、原版与待验版的采样对象，返回不含样本身份的报告。
 * 分阶段运行时也从相同的原始轮次重算汇总，避免沿用旧统计规则。构建无法区分或建库时间缺失时拒绝出报告。 */
export function boardComparisonReport(previousBuild, currentBuild, prepareMs, count, baseline, candidate) {
  if (previousBuild === currentBuild || ![previousBuild, currentBuild].every(id => /^[a-f0-9]{64}$/.test(id)) ||
      !Number.isFinite(prepareMs) || prepareMs < 0) throw new Error('看板构建或建库记录无效')
  const cpu = cpus()
  const environment = { previousBuild, currentBuild, node: process.version, platform: platform(), release: release(),
    arch: arch(), cpu: cpu[0]?.model, cores: cpu.length, memory: totalmem(), viewport: [1440, 900] }
  /** 接收单版原始记录，返回功能组合、各轮证据和正式轮次统计。失败轮也保留，缺失条目由汇总器计数。 */
  function report({ enabled, rounds }) {
    return { enabled, rounds, summary: summarizeBoard(rounds, count).scenarios.commit }
  }
  const current = report(candidate)
  const passed = comparable(baseline, candidate, count) && current.summary.passed
  return { version: 1, environment, dataset: sharedBoard, prepareMs, requested: count,
    baseline: report(baseline), candidate: current, passed }
}

/** 接收 legacy 和 current（两版程序路径）、collect（浏览器采样函数），向标准输出写入对照报告，无业务返回值。
 * 只允许两个不同的程序。种子进程退出后再串行测量副本，拒绝复用已有工作台。任一阶段异常都要回收临时目录。 */
export async function runBoardComparison(legacy, current, collect) {
  const count = Number(process.env.PROJECTS_SAMPLES || '100')
  if (!legacy || !current || !Number.isInteger(count) || count < 1 || count > 1000) throw new Error('程序路径或采样次数错误')
  const old = resolve(legacy)
  const next = resolve(current)
  const previousBuild = await fingerprint(old)
  const currentBuild = await fingerprint(next)
  if (previousBuild === currentBuild) throw new Error('两版程序相同')
  const root = await mkdtemp(join(tmpdir(), 'projects-board-pair-'))
  try {
    const children = []
    const start = performance.now()
    let scope, prepareMs
    try {
      const { api } = await startDashbord(old, join(root, 'seed'), children)
      scope = await seedLegacyBoard(api)
      await checkSharedBoard(api, scope, true)
      prepareMs = performance.now() - start
    } finally {
      await Promise.all(children.map(stop))
    }
    const baseline = await collectBoardBuild(root, old, scope, true, count, collect)
    const candidate = await collectBoardBuild(root, next, scope, false, count, collect)
    const result = boardComparisonReport(previousBuild, currentBuild, prepareMs, count, baseline, candidate)
    console.log(JSON.stringify(result))
    if (!result.passed) process.exitCode = 1
  } finally {
    await rm(root, { recursive: true, force: true, maxRetries: 3 })
  }
}
