#!/usr/bin/env node
/** 项目目录 Q69 的独立浏览器采样。仅操作新建的临时宿主与浏览器，不接受外部服务地址或已有数据目录。 */
import { emptyWorkspace, request, runProjectSample } from './lib/project-sampling.mjs'
import { measureDirectory } from './lib/project-directory-browser.mjs'
import { readFile } from 'node:fs/promises'
import { compareDirectory, prepareComparison } from './lib/project-directory-comparison.mjs'
import { fixture, size, summarize } from './lib/project-directory-samples.mjs'

/** 接收 api（独立宿主请求函数）和 root（本轮临时目录），返回完整操作范围、目标和样本分布，创建或核对失败抛错。
 * 故意串行写入，建库不计入性能分布。所有变更走公开接口，项目模块自身负责事务和同步登记。
 * 只回收由本轮空项目接口返回且预览范围一致的对象，绝不清理已有用户数据。 */
async function prepare(api, root) {
  const mode = process.argv[3]
  if (process.argv.length > 4 || (mode && !['--baseline', '--current'].includes(mode))) throw new Error('未知目录采样选项')
  if (mode) return prepareComparison(api, root, mode === '--baseline')
  const base = await emptyWorkspace(api)
  const live = []
  const archived = []
  const ids = new Set()
  const names = {}
  const term = 'q69-0999'
  let target
  let remote = 0
  for (let i = 0; i < size; i++) {
    const { create, meta, recycle } = fixture(i)
    const row = await request(api, 'POST', base + 'empty', create)
    if (!row.id || ids.has(row.id) || row.name !== create.name) throw new Error('创建回执不符合样本')
    ids.add(row.id)
    const path = base + encodeURIComponent(row.id) + '/'
    if (recycle) {
      const preview = await request(api, 'GET', path + 'recycle/preview')
      if (preview.id !== row.id || !preview.token || preview.batch || preview.active || preview.deployment?.jobs) {
        throw new Error('回收样本预览不符合范围')
      }
      const receipt = await request(api, 'POST', path + 'recycle/project', { action: 'recycle', token: preview.token, batch: '' })
      if (!receipt.ok || receipt.warning) throw new Error('回收样本登记不完整')
      continue
    }
    if (Object.keys(meta).length) {
      const updated = await request(api, 'PUT', path + 'meta', meta)
      if (updated.id !== row.id || !!updated.archived !== !!meta.archived ||
          (meta.repo_remote && updated.repo_remote !== meta.repo_remote)) throw new Error('目录更新与预定样本不符')
    }
    if (meta.repo_remote) remote++
    if (meta.archived) archived.push(row.id)
    else {
      names[row.id] = row.name
      live.push(row.id)
    }
    if (row.name.endsWith(term)) target = row.id
  }
  if (!live.includes(target) || live.length !== 900 || archived.length !== 50 || remote !== 200) {
    throw new Error('项目样本分布发生变化')
  }
  const dataset = { seed: 'projects-directory-v1', size, live: live.length, archived: archived.length,
    recycled: size - live.length - archived.length, remote }
  return { scope: { live, archived, term, target, names }, dataset }
}

/** 接收 browser（独立浏览器）、base（临时宿主根地址）、before（新文档采样脚本）、phase（冷热分类）及 baseline（是否原版）。
 * 返回一轮时长及固定错误分类。新标签隔离组件、焦点和查询，保留同一浏览器的静态资源缓存。
 * 轮询仅取回页面自身的时间记录，协议等待不参与任何分位数。无论采样是否完成都关闭本轮页面。 */
async function sample(browser, base, before, phase, baseline) {
  const errors = browser.errors.length
  let tab
  try {
    tab = await browser.tab(base + '/#projects/all', { before, wait: 0 })
    const report = await tab.until('window.__directorySample', 18000)
    if (!report || report.__error) return { phase, ready: { failure: 'timeout' } }
    // 向当前有焦点的真实按钮发送回车键，确认打开同一项目详情。按键与详情请求在计时结束后执行。
    if (!report.keyboard && report.filter?.ms >= 0) {
      await tab.key('Enter', 0)
      // 旧版详情没有数据标记，必须同时命中原始项目路由和详情标题，避免侧栏仍显示该名称导致误报。
      const opened = await tab.until(baseline
        ? "!!window.__directoryTarget && location.hash === '#projects/' + window.__directoryTarget && Array.from(document.querySelectorAll('.ui-vivid h1,.ui-vivid h2')).some(node => node.textContent.includes(window.__directoryName))"
        : "!!window.__directoryTarget && document.querySelector('[data-project-detail]')?.dataset.projectDetail === window.__directoryTarget", 5000)
      report.keyboard = opened === true ? { opened: true } : { failure: 'open' }
    }
    const browserErrors = browser.errors.length - errors
    return { phase, ...report, browserErrors }
  } catch {
    return { phase, ready: { failure: 'protocol' } }
  } finally {
    // 标签关闭失败时不能继续复用可能残留焦点的窗口。交由采样循环保留失败前全部证据。
    const reply = await tab?.close()
    if (tab && !reply?.result?.success) throw new Error('无法确认标签已关闭')
  }
}

/** 接收 browser（临时浏览器）、base（工作台根地址）、scope（预期目录）和 count（热采样次数）。
 * 返回完整样本和判定。三轮预热独立存档，连续三次取不到目录即停止，防止无限重试掩盖失败。 */
async function collect(browser, base, scope, count) {
  const before = '(' + measureDirectory.toString() + ')(' + JSON.stringify(scope) + ')'
  const rounds = []
  let consecutive = 0
  for (let i = 0; i < count + 4; i++) {
    const phase = !i ? 'cold' : i <= 3 ? 'preheat' : 'warm'
    // 临时宿主由公共采样器启动。只使用本轮传入的地址，避免引用已移出此作用域的宿主实例。
    try {
      const row = await sample(browser, base, before, phase, scope.baseline)
      rounds.push(row)
      consecutive = row.directory?.ms >= 0 ? 0 : consecutive + 1
    } catch {
      // 关闭时调试连接也可能已断开。标记本轮无效并停止，不再等待后续协议超时或丢弃前序样本。
      rounds.push({ phase, ready: { failure: 'close' } })
      break
    }
    if (consecutive >= 3) break
  }
  const summary = summarize(rounds, count, scope.baseline)
  return { rounds, summary }
}

// 对照模式只读两份本机报告，不执行传入的程序。原版超限仍可作基准，待验版本超限则以失败退出。
if (process.argv[2] === '--compare') {
  if (process.argv.length !== 5) throw new Error('请依次提供原版和待验版目录报告')
  const baseline = JSON.parse(await readFile(process.argv[3], 'utf8'))
  const current = JSON.parse(await readFile(process.argv[4], 'utf8'))
  const result = compareDirectory(baseline, current)
  console.log(JSON.stringify(result))
  if (!result.current.passed) process.exitCode = 1
} else {
  await runProjectSample(prepare, collect)
}
