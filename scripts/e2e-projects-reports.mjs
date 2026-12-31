#!/usr/bin/env node
/** 项目复盘联验。使用临时库、真实周报汇总和公开笔记能力，关闭项目 AI，不连接模型。
 * 任务、笔记及下载文件均只在本轮创建。清理后仅保留构建指纹和布尔检查结果，不归档正文或操作标识。 */
import { randomUUID } from 'node:crypto'
import { mkdtemp, mkdir, readFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 name（检查项字符串）与 ok（布尔判定），无返回值。失败后立即停止，避免在错误窗口继续写入。 */
function record(name, ok) {
  report.checks[name] = ok === true
  if (!report.checks[name]) throw new Error(name)
}

/** 接收 api（临时宿主请求函数），返回同一周、同一迭代的项目样本。路由异常、时间跨界或写入回执不符时拒绝。 */
async function prepare(api) {
  const base = await emptyWorkspace(api)
  const project = await request(api, 'POST', base + 'empty', { name: '复盘样本', operation_id: randomUUID() })
  const root = base + encodeURIComponent(project.id)
  const day = new Intl.DateTimeFormat('sv-SE').format(new Date())
  const iteration = await request(api, 'POST', root + '/iterations', {
    title: '本轮验收', cadence: 'week', start: day, operation_id: randomUUID(),
  })
  // 采用不同量级的点数和分钟，分别核实存储成功和报告没有把估计值记为实耗。
  const tasks = []
  for (const [title, status, extra] of [
    ['已交付样本', 'done', { work: { estimate: 87654, timing: { minutes: 76543 } } }],
    ['取消样本', 'done', { end_reason: 'cancelled' }],
    ['跟进样本', 'todo', {}],
    ['阻塞样本', 'todo', { dependency_edit: { blocked: true, waiting: false, task_ids: [] } }],
  ]) {
    tasks.push(await request(api, 'POST', root + '/tasks', {
      title, status, ...extra, iteration_id: iteration.id, operation_id: randomUUID(), remind_minutes: -1,
    }))
  }
  record('inputs', tasks[0].work?.estimate === 87654 && tasks[0].work.timing?.minutes === 76543 &&
    tasks[1].end_reason === 'cancelled' && tasks[3].work?.blocked === true)
  const policy = await request(api, 'GET', root + '/ai/policy')
  const disabled = await request(api, 'POST', root + '/ai/policy', { ...policy, policy: 'disabled' })
  record('disabled', disabled.policy === 'disabled')
  const weekly = await request(api, 'GET', '/api/workspace/weekly/current')
  const section = weekly.sections.filter(row => row.module === 'projects')
  const metrics = section[0]?.metrics
  record('weekly', section.length === 1 && !section[0].error && weekly.from <= day && day <= weekly.to &&
    metrics?.length === 2 && metrics.some(row => row.label === '完成任务' && row.current === 1) &&
    metrics.some(row => row.label === '新建任务' && row.current === 4) && !/76543|87654|样本/.test(JSON.stringify(section)))
  return { id: project.id, root, day, iteration: iteration.id, from: weekly.from, to: weekly.to }
}

/** 接收 root（项目路由前缀），在页面挂载前安装观察器，无返回值。仅在笔记所有者已确认创建后模拟回执丢失或延迟。
 * 所有请求原样交给宿主，借真实操作标识和目录子项数验证重试不会重复保存。 */
function observe(root) {
  const p = window.reportProbe = { ai: 0, reads: 0, saves: [], verified: 0 }
  const send = window.fetch.bind(window)
  /** 接收 input（地址或请求）及 init（请求配置），返回原始响应。模拟失联时在服务端提交后拒绝一次。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (url.origin !== location.origin) return send(input, init)
    if (url.pathname.startsWith(root + '/ai/') && (init?.method || input.method) === 'POST') p.ai++
    if (url.pathname === root + '/reports/preview') p.reads++
    if (url.pathname !== '/api/broker/v1/call' || !p.track) return send(input, init)
    const call = JSON.parse(init?.body ?? '{}')
    if (call.capability !== 'notes.create.v1') return send(input, init)
    p.saves.push(call.input.id)
    const reply = await send(input, init)
    const result = (await reply.clone().json()).result
    if (reply.ok && result?.verified_create && result.id === call.input.id && result.content === p.markdown &&
        result.parent_id === p.root && call.input.markdown === p.markdown) p.verified++
    if (p.saves.length === p.verified && [1, 3].includes(p.verified)) throw new TypeError('模拟已提交后回执丢失')
    // 第二次写入已由所有者确认，等页面恢复事件撤下预览后再交付。只延迟响应，不伪造回执或笔记内容。
    if (p.saves.length === 2) await new Promise(resolve => { p.release = resolve })
    return reply
  }
  /** 接收 text（按钮标题），返回可见可用的同名按钮，找不到时为空。 */
  p.button = text => [...document.querySelectorAll('button:enabled')].find(el => el.getClientRects().length && el.innerText.trim() === text)
  /** 接收 label（字段名），返回复盘表单控件，未挂载时为空。 */
  p.field = label => document.querySelector('[aria-label="' + label + '"]')
  /** 无参数，返回复盘表单根节点，资料页未加载时为空。 */
  p.panel = () => p.field('报告类型')?.closest('fieldset')
  /** 无参数，返回预览正文，未生成时为空串。 */
  p.body = () => p.panel()?.querySelector('pre')?.textContent ?? ''
  /** 无参数，返回人工确认勾选框。未绑定主目录时不得伪造控件。 */
  p.approval = () => [...p.panel().querySelectorAll('label')].find(el => el.innerText.includes('确认保存正文'))?.querySelector('input')
  /** 接收 label、value（字段名和新值字符串），触发浏览器受控输入。控件不可用时终止，无返回值。 */
  p.fill = (label, value) => {
    const el = p.field(label)
    if (!el || el.matches(':disabled')) throw new Error('控件不可编辑')
    Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), 'value').set.call(el, value)
    el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  }
}

/** 接收 file（本次临时下载路径）和 body（已展示的 Markdown），返回字节是否一致。只等待未落盘的文件，读取错误抛出。 */
async function matchesDownload(file, body) {
  for (let i = 0; i < 60; i++) {
    try {
      return (await readFile(file)).equals(Buffer.from(body))
    } catch (error) {
      if (error.code !== 'ENOENT') throw error
      await sleep(100)
    }
  }
  return false
}

/** 接收 app（宿主）、browser（临时浏览器）、sample（样本标识和日期），返回完成信号。操作均只点击一次，页面或协议错误时终止。 */
async function exercise(app, browser, sample) {
  const before = '(' + observe.toString() + ')(' + JSON.stringify(sample.root) + ')'
  const tab = await browser.tab(app.base + '/#projects/' + sample.id, { before, wait: 0 })
  const downloads = await tab.allowDownloads()
  await mkdir(downloads, { recursive: true })
  /** 接收 name（检查名）和 expression（只读条件），等待异步状态就绪。超时或页面异常按失败处理。 */
  async function check(name, expression) {
    record(name, await tab.until('((p) => !!p && !!(' + expression + '))(window.reportProbe)', 10000))
  }
  /** 接收 code（脚本字符串），返回完成信号。异常时不记录输入内容。 */
  async function act(code) {
    if (await tab.eval('((p) => {' + code + ';return true})(window.reportProbe)') !== true) throw new Error('页面操作失败')
  }
  /** 接收 label（操作按钮名称），点击一次，缺少按钮时失败。 */
  async function click(label) {
    await act('p.button(' + JSON.stringify(label) + ').click()')
  }
  await check('navigation', 'p.button("概览")?.closest("nav")')
  await click('概览')
  await check('overview', 'p.button("查看资料")')
  await click('查看资料')
  await check('unlinked', 'p.button("新建项目文档") && p.panel()')
  await click('新建项目文档')
  await check('linked', 'p.button("新建子笔记") && p.button("生成预览")')
  const tree = await request(app.api, 'GET', sample.root + '/note-tree')
  record('emptyRoot', tree.status === 'linked' && tree.root?.id === tree.note_id && tree.children.length === 0)
  await act('p.root = ' + JSON.stringify(tree.note_id) + '; p.track = true')
  const kinds = { week: '周报', day: '日报', month: '月报', iteration: '迭代报告', release: '版本报告', incident: '故障复盘', archive: '归档报告' }
  for (const [kind, title] of Object.entries(kinds)) {
    await act('p.fill("报告类型", "' + kind + '")')
    if (kind === 'iteration') {
      await check('iterationReady', 'p.field("选择迭代")?.options.length === 2')
      await act('p.fill("选择迭代", ' + JSON.stringify(sample.iteration) + ')')
    }
    await check(kind + 'Ready', 'p.button("生成预览") && !p.body()')
    await click('生成预览')
    await check(kind + 'Preview', 'p.body().includes(" · ' + title + ' · ") && p.button("下载 Markdown") && p.approval()')
    const body = await tab.eval('reportProbe.body()')
    record(kind + 'Counts', body.includes('期间新建 4 项，交付 1 项') && body.includes('未统计实际耗时') &&
      body.includes('已交付样本') && !body.includes('取消样本') && body.includes('仍在跟进（1）') &&
      body.includes('阻塞或等待（1）') && body.includes('阻塞样本') && !/76543|87654/.test(body))
    if (kind === 'week') record('sameWeek', body.includes(sample.from + ' 至 ' + sample.to))
    await check(kind + 'Isolated', '!p.field("人工反思").value && !p.field("下一步").value && !p.approval().checked && !p.field("润色栏目")')
    await act('p.fill("下一步", "' + title + '后续核对")')
    await act('p.fill("人工反思", "' + title + '复核完成")')
    await check(kind + 'Edited', 'p.body().includes("' + title + '后续核对") && p.body().includes("' + title + '复核完成")')
    const markdown = await tab.eval('reportProbe.body()')
    await click('下载 Markdown')
    const key = kind === 'iteration' ? sample.iteration : sample.day
    record(kind + 'Download', await matchesDownload(join(downloads, 'project-' + kind + '-' + key + '.md'), markdown))
  }
  await check('readOnly', 'p.reads === 14 && !p.ai && !p.saves.length')
  await act('p.fill("报告类型", "week")')
  await click('生成预览')
  await check('restored', 'p.field("人工反思")?.value === "周报复核完成" && p.field("下一步")?.value === "周报后续核对" && !p.approval().checked')
  await act('p.approval().click()')
  await act('p.fill("人工反思", "重新核对后的反思")')
  await check('edited', '!p.approval().checked && !p.button("保存到主笔记")')
  await act('p.markdown = p.body(); p.approval().click()')
  await click('保存到主笔记')
  await check('lostReceipt', 'p.verified === 1 && p.saves.length === 1 && p.button("生成预览") && document.body.innerText.includes("报告保存未确认")')
  const saved = await request(app.api, 'GET', sample.root + '/note-tree')
  record('saved', saved.children.length === 1 && saved.children[0].title.includes('周报'))
  // 原窗口主动重新核对同一份内容，不能因隐藏期间撤销预览就丢失已提交请求的身份。
  await act('window.dispatchEvent(new PageTransitionEvent("pageshow", {persisted:true}))')
  await check('suspended', '!p.body() && p.saves.length === 1')
  await click('生成预览')
  await check('rechecked', 'p.body() === p.markdown && !p.approval().checked && p.saves.length === 1')
  await act('p.approval().click()')
  await click('保存到主笔记')
  await check('retry', 'p.saves.length === 2 && p.verified === 2 && p.release')
  const final = await request(app.api, 'GET', sample.root + '/note-tree')
  record('oneNote', final.children.length === 1 && final.children[0].id === saved.children[0].id)
  await check('sameRequest', 'p.saves[0] === p.saves[1] && !p.ai')
  await act('window.dispatchEvent(new PageTransitionEvent("pageshow", {persisted:true}))')
  await check('held', '!p.body() && !p.button("生成预览")')
  await act('p.release()')
  await check('noRedirect', 'location.hash.includes("projects") && p.button("生成预览") && document.body.innerText.includes("报告已保存")')
  // 同一范围再次主动保存不同正文。第二次丢失回执后继续修改，也不能拿旧操作号覆盖已存在的笔记。
  await click('生成预览')
  await check('newPreview', 'p.body() === p.markdown && !p.approval().checked')
  for (const [index, reflection] of ['新增的复盘内容', '补充后的复盘内容'].entries()) {
    await act('p.fill("人工反思", "' + reflection + '")')
    await check('edit' + index, 'p.body().includes("' + reflection + '") && !p.approval().checked')
    await act('p.markdown = p.body(); p.approval().click()')
    await click('保存到主笔记')
    if (!index) await check('lostEdit', 'p.verified === 3 && p.button("生成预览") && document.body.innerText.includes("报告保存未确认")')
  }
  await check('opened', 'location.hash.includes("notes") && document.body.innerText.includes("补充后的复盘内容")')
  await check('distinctWrites', '!p.ai && p.verified === 4 && p.saves.length === 4 && new Set(p.saves).size === 3')
  const edited = await request(app.api, 'GET', sample.root + '/note-tree')
  record('threeNotes', edited.children.length === 3 && edited.children.some(row => row.id === saved.children[0].id))
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const report = { version: 1, build: await fingerprint(binary), checks: {} }
const dir = await mkdtemp(join(tmpdir(), 'projects-reports-'))
const children = []
let browser
try {
  const app = await startDashbord(binary, join(dir, 'data'), children)
  const sample = await prepare(app.api)
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  await exercise(app, browser, sample)
} catch (error) {
  report.failure = Object.hasOwn(report.checks, error.message) ? error.message : 'unexpected'
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
report.browserErrors = browser?.errors.length ?? 0
report.passed = !report.failure && !report.browserErrors && Object.values(report.checks).every(Boolean)
console.log(JSON.stringify(report))
if (!report.passed) process.exitCode = 1
