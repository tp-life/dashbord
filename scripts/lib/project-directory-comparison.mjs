/** 跨版本目录联验只读写本轮临时文件与公开项目接口。旧版不支持回收和空项目，另建双方共有的数据集。 */
import { mkdir, realpath, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { isDeepStrictEqual } from 'node:util'
import { distribution, fixture, size, summarize, validDirectoryPage } from './project-directory-samples.mjs'
import { request } from './project-sampling.mjs'

// 行情和远程访问的默认开关随发行版变化。只保留两个版本均提供且默认可用的模块，防止额外启动工作改变首屏数据。
const sharedFeatures = ['home', 'network', 'notes', 'projects', 'rss', 'schedule']

/** 接收 report（原始报告对象）及 baseline（是否原版），返回按热导航重新统计的指标与每轮总字节数。
 * 不信任上次输出的通过标记。所有轮次必须齐全，原版即使超预算仍可作为对照，但缺少计时或交互失败必须拒绝。 */
function checkedReport(report, baseline) {
  const { environment, rounds, requested, source } = report
  if (report.version !== 1 || source !== (baseline ? 'legacy-list' : 'list-page') || !/^[a-f0-9]{64}$/.test(environment.build) ||
      !environment.browser || !environment.cpu || !environment.node || !environment.platform || !environment.release ||
      !environment.arch || !(environment.cores > 0) || !(environment.memory > 0) ||
      !isDeepStrictEqual(environment.viewport, [1440, 900]) || !isDeepStrictEqual(environment.enabled, sharedFeatures) ||
      !Number.isInteger(requested) || requested < 100 || rounds.length !== requested + 4) {
    throw new Error('目录报告的构建、环境或样本量不符合要求')
  }
  const bytes = []
  for (const [index, row] of rounds.entries()) {
    const phase = index === 0 ? 'cold' : index <= 3 ? 'preheat' : 'warm'
    if (row.phase !== phase || row.browser !== environment.browser || row.browserErrors !== 0 ||
        row.keyboard?.opened !== true || !row.pages?.length) throw new Error('目录轮次或交互记录不完整')
    // 冷导航和预热不进入热分布，但缺失中间步骤说明当轮未完成指定流程，不能继续给出同条件结论。
    for (const key of ['ready', 'directory', 'first', 'empty', 'repeat', 'filter']) {
      if (!Number.isFinite(row[key]?.ms) || row[key].ms < 0 || row[key].failure) throw new Error('目录交互证据缺失')
    }
    // 只有一轮内的全部页面相加才能与旧版全量响应比较，禁止按页混算单次导航的字节数。
    let total = 0
    for (const page of row.pages) {
      if (!validDirectoryPage(page, baseline)) throw new Error('目录请求证据缺失')
      total += page.bytes
    }
    if (phase === 'warm') bytes.push({ ms: total })
  }
  const { metrics, coverage, passed } = summarize(rounds, requested, baseline)
  if (Object.values(coverage).some(value => value !== 0) ||
      Object.values(metrics).some(metric => metric.errors || metric.timeouts)) throw new Error('存在失败或缺失的目录样本')
  const { p50, p95, max } = distribution(bytes)
  return { build: environment.build, metrics, totalBytes: { p50, p95, max }, passed }
}

/** 接收 baseline 和 current（两个版本的原始 JSON 报告），返回可逐项对照的分布。相同程序、数据或环境不符时抛错。 */
export function compareDirectory(baseline, current) {
  const { build: previous, ...before } = baseline.environment
  const { build: next, ...after } = current.environment
  if (previous === next || !isDeepStrictEqual(before, after) || baseline.requested !== current.requested ||
      !isDeepStrictEqual(baseline.dataset, current.dataset) ||
      !isDeepStrictEqual(current.dataset, { seed: 'projects-directory-shared-v1', size, live: 950, archived: 50,
        recycled: 0, remote: 200, local: 800 })) throw new Error('两份目录报告不具备对照条件')
  return { baseline: checkedReport(baseline, true), current: checkedReport(current, false) }
}

/** 接收 api（临时宿主请求函数），异步对齐功能开关，无业务返回值。缺少共同模块或开关调整未生效均中止。
 * 仅在独立空库中通过宿主的功能设置调整，不引用业务模块实现，也不修改开发者的工作台配置。 */
export async function alignDirectoryFeatures(api) {
  const features = await request(api, 'GET', '/api/features')
  for (const feature of features) {
    const enabled = sharedFeatures.includes(feature.id)
    if (feature.enabled !== enabled) {
      await request(api, 'PUT', '/api/features/' + encodeURIComponent(feature.id), { enabled })
    }
  }
  const active = (await request(api, 'GET', '/api/features')).filter(item => item.enabled).map(item => item.id).sort()
  if (JSON.stringify(active) !== JSON.stringify(sharedFeatures)) throw new Error('两版共同功能组合不可用')
}

/** 接收 index（从零开始的整数），返回唯一名称、归档状态与可选远端地址。越界由原始样本生成器拒绝。
 * 名称与文件名保持一致，两版都能通过相同关键词命中同一项目，原回收组在这里保留为本地项目。 */
export function sharedProject(index) {
  const { meta, create } = fixture(index)
  return { name: create.name.split(' ').at(-1), archived: !!meta.archived, remote: meta.repo_remote || '' }
}

/** 接收 api（临时请求函数）、root（本轮临时目录字符串）及 baseline（是否原版），返回匿名分布与页面核对范围。
 * 先区分两代接口、确认空库，再批量登记。文件没有可执行权限，远端只登记引用。任何部分失败均废弃整个临时库。 */
export async function prepareComparison(api, root, baseline) {
  const hub = '/api/projects-hub'
  const page = await api('GET', hub + '/list-page?view=summary')
  if (baseline ? ![404, 405].includes(page.status) : page.status !== 200 || page.json?.items?.length !== 0) {
    throw new Error('目录接口与指定构建代际不符')
  }
  const initial = await request(api, 'GET', hub)
  if (!Array.isArray(initial) || initial.length) throw new Error('要求独立空工作台')
  await alignDirectoryFeatures(api)
  const dir = join(await realpath(root), 'local')
  await mkdir(dir)
  const expected = new Map()
  const dirs = []
  const items = []
  for (let index = 0; index < size; index++) {
    const row = sharedProject(index)
    expected.set(row.name, row)
    if (row.remote) items.push({ name: row.name, repo_url: row.remote })
    else {
      const path = join(dir, row.name)
      await writeFile(path, '', { flag: 'wx', mode: 0o600 })
      dirs.push(path)
    }
  }
  const local = await request(api, 'POST', hub + '/import', { dirs })
  const remote = await request(api, 'POST', hub + '/remote/import', { items, mode: 'reference' })
  if (local.length !== dirs.length || remote.mode !== 'reference' || remote.results.length !== items.length) {
    throw new Error('目录导入回执数量不符')
  }
  const ids = new Map()
  for (const receipt of [...local, ...remote.results]) {
    const row = receipt.project
    if (receipt.error || receipt.existed || !row?.id || !expected.has(row.name) || ids.has(row.id)) {
      throw new Error('样本项目身份不符')
    }
    ids.set(row.id, row.name)
    if (expected.get(row.name).archived) {
      await request(api, 'PUT', hub + '/' + encodeURIComponent(row.id) + '/meta', { archived: true })
    }
  }
  // 不用导入回执推断最终状态。逐一核对持久化身份与路径，拒绝去重、误绑定、意外克隆或丢失归档。
  const live = [], archived = []
  const names = {}
  const term = 'q69-0999'
  let target
  for (const row of await request(api, 'GET', hub)) {
    const wanted = expected.get(row.name)
    if (!wanted || ids.get(row.id) !== row.name || !!row.archived !== wanted.archived ||
        (row.repo_remote || '') !== wanted.remote || (row.local_dir || '') !== (wanted.remote ? '' : join(dir, row.name))) {
      throw new Error('持久化目录与预设数据不同')
    }
    expected.delete(row.name)
    names[row.id] = row.name
    if (row.name === term) target = row.id
    if (row.archived) archived.push(row.id)
    else live.push(row.id)
  }
  if (expected.size || !live.includes(target) || live.length !== 950 || archived.length !== 50 || items.length !== 200) {
    throw new Error('跨版本对照样本分布发生变化')
  }
  const dataset = { seed: 'projects-directory-shared-v1', size, live: live.length, archived: archived.length,
    recycled: 0, remote: items.length, local: dirs.length }
  return { scope: { baseline, live, archived, names, target, term }, dataset }
}
