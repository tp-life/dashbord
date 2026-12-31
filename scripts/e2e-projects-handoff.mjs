#!/usr/bin/env node
/** 使用独立工作台、浏览器下载目录和无远端 Git 仓库核对手工交接。只模拟代理交付，不发送资料或运行回报命令。
 * 所有文件在退出时删除，报告仅归档构建指纹和布尔结果，不含目录、任务、提交或文件正文。 */
import { randomUUID } from 'node:crypto'
import { mkdir, mkdtemp, readFile, readdir, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { sleep, startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository, prepareHandoff } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 path（单个任务的交接接口前缀），在本轮页面安装观察器，无返回值。保留原始网络响应及错误。 */
function observe(path) {
  const p = window.handoffProbe = { reports: 0, downloads: 0, saves: 0, reads: 0 }
  const templates = path.split('/tasks/')[0] + '/handoff-templates'
  const send = window.fetch.bind(window)
  /** 接收 input（地址或请求）及 init（请求配置），返回真实响应。延后已成功的导出或保存，核对撤权与重启后的迟到回执。 */
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : input, location.href)
    if (url.pathname === path + 'report') p.reports++
    const save = url.pathname === templates && (init?.method ?? input.method) === 'POST'
    if (save) p.saves++
    else if (url.pathname === templates) p.reads++
    const response = await send(input, init)
    if (save && p.holdSave && response.ok) {
      p.holdSave = false
      await response.clone().arrayBuffer()
      await new Promise(resolve => { p.releaseSave = resolve })
      p.saveDelivered = true
    }
    if (url.pathname === path + 'export' && p.hold && response.ok) {
      p.hold = false
      await response.clone().arrayBuffer()
      await new Promise(resolve => { p.release = resolve })
      p.delivered = true
    }
    return response
  }
  const click = HTMLAnchorElement.prototype.click
  /** 无参数，记录真实下载尝试后转交浏览器。即使浏览器拦截重复文件，撤权后误点下载仍能被验收发现。 */
  HTMLAnchorElement.prototype.click = function () {
    if (this.download) p.downloads++
    return click.call(this)
  }
  /** 无参数，返回最上层窗口，无弹窗时返回空值，避免误操作底层任务。 */
  p.dialog = () => [...document.querySelectorAll('[role=dialog]')].at(-1)
  /** 接收 selector（选择器），返回窗口内首个控件，无匹配时返回空值。 */
  p.find = selector => p.dialog()?.querySelector(selector)
  /** 接收 text（固定按钮文字），返回唯一可用按钮，缺失或歧义时返回空值。 */
  p.button = text => {
    const list = [...p.dialog().querySelectorAll('button:enabled')].filter(el => el.getClientRects().length && el.innerText.trim() === text)
    return list.length === 1 ? list[0] : null
  }
  /** 接收 el（文本框或下拉框）和 value（目标字符串），触发框架受控输入，无返回值。拒绝跳过禁用状态。 */
  p.edit = (el, value) => {
    if (el.matches(':disabled')) throw new Error('控件不可编辑')
    Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), 'value').set.call(el, value)
    el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true }))
  }
  /** 无参数，返回导入原文控件，窗口关闭时为空。 */
  p.raw = () => p.find('[aria-label="代理回报 JSON"]')
  /** 无参数，返回简报编辑框，未生成时为空。 */
  p.draft = () => p.find('[aria-label="Markdown 简报"]')
  /** 无参数，返回当前回报中唯一的提交勾选框，没有核对结果时为空。 */
  p.commit = () => [...p.dialog().querySelectorAll('label')].find(el =>
    /^(?:[a-f0-9]{40}|[a-f0-9]{64})$/.test(el.textContent.trim()))?.querySelector('input[type=checkbox]')
}

/** 接收 file（临时下载路径）和 body（预览原文），返回最终文件是否逐字节一致。只重试浏览器尚未完成的下载。 */
async function downloaded(file, body) {
  for (let count = 0; count < 60; count++) {
    try {
      return (await readFile(file)).equals(Buffer.from(body))
    } catch (err) {
      if (err.code !== 'ENOENT') throw err
      await sleep(100)
    }
  }
  return false
}

/** 接收 app（临时宿主）、browser（浏览器）、root（项目接口）、task（合成任务）、sample（交接仓库）、checks（检查表）及 restart（同库重启函数）。
 * 返回完成信号，遇到协议错误或任一检查不成立时立即终止，避免后继动作作用在错误窗口。 */
async function exercise(app, browser, root, task, sample, checks, restart) {
  const path = root + '/tasks/' + encodeURIComponent(task.id) + '/handoff/'
  const before = '(' + observe.toString() + ')(' + JSON.stringify(path) + ')'
  const tab = await browser.tab(app.base + '/#projects/' + task.project_id, { wait: 0, before })
  const downloads = await tab.allowDownloads()
  await mkdir(downloads, { recursive: true })
  const file = join(downloads, 'task-' + task.number + '-handoff.md')
  /** 接收 name（固定检查名）与 ok（检查结果），无返回值。调试协议的异常对象不能当作通过。 */
  function record(name, ok) {
    checks[name] = ok === true
    if (!checks[name]) throw new Error(name)
  }
  /** 接收 name（检查名）和 expression（页面只读表达式），等待异步渲染结束，超时抛出检查名。 */
  async function check(name, expression) {
    record(name, await tab.until('((p) => !!p && !!(' + expression + '))(window.handoffProbe)', 10000))
  }
  /** 接收 code（页面操作字符串），返回完成信号。只派发一次动作，操作失败不重试。 */
  async function act(code) {
    if (await tab.eval('((p) => {' + code + ';return true})(window.handoffProbe)') !== true) throw new Error('页面操作失败')
  }
  /** 接收 label（按钮文字），等待单次点击完成，缺少按钮时失败。 */
  async function click(label) {
    await act('p.button(' + JSON.stringify(label) + ').click()')
  }
  /** 接收 stage（步骤名），打开交接并选中唯一工作树，返回完成信号。未绑定、重复工作树或锁定时终止。 */
  async function open(stage) {
    await click('手工交接')
    await check(stage + 'Tree', 'p.find("fieldset select")?.options.length === 2')
    await act('const tree = p.find("fieldset select"); p.edit(tree, tree.options[1].value)')
    await check(stage + 'Ready', 'p.button("生成可编辑简报") && p.raw()?.value === ""')
  }
  /** 接收 level（等级字符串），返回下载中约定的回报对象。预览、落盘、任务归属、起点和本机记录须同时匹配。 */
  async function exportBrief(level) {
    await click('生成可编辑简报')
    await check(level + 'Rules', level === 'L1' ? 'p.draft()?.value.includes("本次未读取仓库规则") && !p.draft().value.includes("样本根规则")'
      : 'p.draft()?.value.includes("样本根规则") && p.draft().value.includes("样本子目录规则")')
    await act('p.edit(p.draft(), p.draft().value + "\\n人工核对标记\\n/Users/private/example.txt")')
    await click('预览脱敏内容与回报格式')
    await check(level + 'Preview', 'p.button("确认下载 Markdown") && p.find("pre")')
    const text = await tab.eval('handoffProbe.find("pre").textContent')
    record(level + 'Edited', text.includes('人工核对标记') && !text.includes('/Users/private') &&
      text.includes('## 交接基线\n' + level + ' ·') && text.includes('\n- src\n'))
    await click('确认下载 Markdown')
    record(level + 'Downloaded', await downloaded(file, text))
    const result = JSON.parse((await readFile(file, 'utf8')).split('~~~json\n').at(-1).split('\n~~~')[0])
    record(level + 'Bound', result.task_id === task.id && result.base_sha === sample.base && result.version === 1)
    await rm(file)
    await check(level + 'Consumed', '!p.button("确认下载 Markdown") && p.button("预览脱敏内容与回报格式")')
    const context = await request(app.api, 'GET', root + '/ai/context?task_id=' + encodeURIComponent(task.id))
    record(level + 'Receipt', context.recent?.some(row => row.action === 'handoff-export' && row.level === level && row.success))
    return result
  }
  await check('project', 'document.querySelector("[data-project-detail]")?.dataset.projectDetail === ' + JSON.stringify(task.project_id))
  await act('window.dispatchEvent(new CustomEvent("dashbord:open-ref", {detail:{module:"projects",tab:' + JSON.stringify(task.project_id) + ',ref:"tab:plan"}}))')
  await check('card', 'document.querySelector("[data-task-return]")?.innerText.includes("交接样本")')
  await act('document.querySelector("[data-task-return]").click()')
  await check('task', 'p.button("手工交接")')
  await click('交接模板')
  await check('templateReady', 'p.find("fieldset select:enabled")?.value === ""')
  await act('p.edit(p.find("fieldset input"), "交接范围")')
  await act('p.edit(p.find("fieldset textarea"), "逐项核实目录边界")')
  await click('保存模板')
  await check('templateSaved', 'p.dialog().innerText.includes("模板已保存") && p.find("fieldset select:enabled")?.options.length === 2')
  await click('关闭')
  await check('templateClosed', 'p.button("手工交接")')
  await open('first')
  const template = 'p.find("select[aria-label=交接模板]")'
  await act('p.edit(p.find("fieldset textarea"), "src")')
  await act('p.edit(' + template + ', "review")')
  await exportBrief('L1')
  await click('清空并重选模板')
  await check('customOption', 'p.find("optgroup option")?.textContent.includes("交接范围")')
  await act('p.edit(' + template + ', p.find("optgroup option").value)')
  await act('p.find("fieldset input[type=checkbox]").click()')
  const result = await exportBrief('L2')
  await check('customDraft', 'p.draft().value.includes("逐项核实目录边界")')
  const head = await sample.deliver()
  const raw = JSON.stringify({ ...result, summary: '人工交付样本', files: ['src/result.txt'], commits: [head], tests: ['未运行'] })
  const repeated = '{"summary":"重复",' + raw.slice(1)
  const selector = '[role=dialog] input[type=file][accept*="json"]'
  await writeFile(join(dir, 'report.json'), repeated)
  await writeFile(join(dir, 'invalid.json'), Buffer.from([123, 255, 125]))
  await tab.selectSample(selector, 'report.json')
  await check('localOnly', 'p.raw()?.value === ' + JSON.stringify(repeated) + ' && p.reports === 0')
  await click('核对任务和提交范围')
  await check('duplicate', 'p.dialog().innerText.includes("不含重复或未知字段") && !p.commit() && p.reports === 1')
  await writeFile(join(dir, 'report.json'), raw)
  await tab.selectSample(selector, 'report.json')
  await check('reselect', 'p.raw()?.value === ' + JSON.stringify(raw) + ' && p.reports === 1')
  await click('核对任务和提交范围')
  await check('fileReview', 'p.commit()?.matches(":enabled") && p.dialog().innerText.includes("代理自报 · 未经本机复验")')
  await check('outside', '[...p.dialog().querySelectorAll("li")].some(el => el.innerText.includes("outside.txt") && el.innerText.includes("目标目录外") && el.innerText.includes("代理未列出"))')
  await act('[...p.dialog().querySelectorAll("li")].find(el => el.innerText.includes("src/result.txt")).querySelector("button").click()')
  await check('patch', 'p.find("li pre")?.textContent.includes("交接内容已核对")')
  await tab.selectSample(selector, 'invalid.json')
  await check('badEncoding', 'p.dialog().innerText.includes("无法读取回报") && !p.commit() && !p.find("li pre") && p.raw().value === ' + JSON.stringify(raw))
  await click('清空并重选模板')
  await act('p.edit(' + template + ', "review")')
  await act('p.edit(p.raw(), " " + p.raw().value)')
  await click('核对任务和提交范围')
  const select = '复核并加入任务编辑框，稍后保存'
  await check('readOnly', 'p.commit()?.matches(":disabled") && !p.button("' + select + '") && p.reports === 3')
  await act('p.edit(' + template + ', "feature")')
  await check('discarded', '!p.commit() && p.raw()?.value.startsWith(" ")')
  await click('核对任务和提交范围')
  await check('pasteReview', 'p.commit()?.matches(":enabled") && p.reports === 4')
  await act('p.commit().click()')
  await click(select)
  await check('candidate', 'p.button("手工交接") && [...p.dialog().querySelectorAll("code")].some(el => el.textContent === ' + JSON.stringify(head) + ')')
  await open('second')
  await click('生成可编辑简报')
  await check('newDraft', 'p.draft() && !p.draft().value.includes("人工核对标记")')
  await click('预览脱敏内容与回报格式')
  await check('newPreview', 'p.button("确认下载 Markdown")')
  // 目录、分支、提交都相同，只有目录身份不同。旧确认应在宿主被拒绝，重新打开后同样的输入才可用。
  await sample.replaceClone(head)
  await click('确认下载 Markdown')
  await check('replaced', 'p.dialog().innerText.includes("工作树目录已变化") && !p.button("确认下载 Markdown") && p.downloads === 2')
  await click('关闭')
  await check('closed', 'p.button("手工交接")')
  await open('replacement')
  await click('生成可编辑简报')
  await check('replacementDraft', 'p.button("预览脱敏内容与回报格式")')
  await click('预览脱敏内容与回报格式')
  await check('replacementPreview', 'p.button("确认下载 Markdown")')
  await act('p.hold = true')
  await click('确认下载 Markdown')
  await check('held', 'p.release && p.downloads === 2')
  const stopAction = 'handoffProbe.button("停止本机项目 AI 并撤销确认").click()'
  const warning = '停止本机此项目的所有 AI 请求并清空交接草稿？已下载的简报和外部代理仍需自行处理。'
  await tab.confirmAction(stopAction, warning, false)
  await check('cancelStop', 'p.draft() && p.find("fieldset").disabled && !p.delivered')
  await tab.confirmAction(stopAction, warning, true)
  await check('revoked', 'p.dialog().innerText.includes("已撤销本机确认") && !p.draft() && !p.raw()')
  await act('p.release()')
  await check('lateResponse', 'p.delivered && p.downloads === 2')
  const plan = await request(app.api, 'GET', root + '/plan')
  record('unchanged', plan.tasks.length === 1 && plan.tasks[0].id === task.id && plan.tasks[0].updated_at === task.updated_at &&
    plan.tasks[0].status === task.status && !Object.keys(plan.tasks[0].work?.development ?? {}).length)
  record('noExtraDownload', await tab.eval('handoffProbe.downloads === 2') === true && !(await readdir(downloads)).length)

  // 同一数据库只有一个面板所有者。用真正的宿主重启更换窗口范围，不用刷新页面或修改列表响应模拟换账号。
  await click('关闭')
  await check('backToTask', 'p.button("交接模板")')
  await click('交接模板')
  await check('existingTemplate', 'p.find("fieldset select:enabled")?.options.length === 2')
  await act('p.edit(p.find("fieldset input"), "恢复后复核")')
  await act('p.edit(p.find("fieldset textarea"), "确认编辑身份与项目版本")')
  const resume = 'window.dispatchEvent(new PageTransitionEvent("pageshow", {persisted:true}))'
  await act('p.initialReads = p.reads; ' + resume)
  await check('sameOwnerDraft', 'p.reads > p.initialReads && p.find("fieldset textarea")?.value === "确认编辑身份与项目版本" && p.button("保存模板")')
  await act('p.holdSave = true')
  await click('保存模板')
  await check('savePending', 'p.releaseSave && p.saves === 2')
  const route = root + '/handoff-templates'
  const old = await request(app.api, 'GET', route)
  await restart()
  const fresh = await request(app.api, 'GET', route)
  record('changedScope', fresh.scope !== old.scope && fresh.updated_at === old.updated_at && fresh.items.length === 2)
  await act(resume)
  const expired = 'p.dialog()?.innerText.includes("请关闭后重新打开模板") && !p.find("textarea") && !p.button("保存模板")'
  await check('identityExpired', expired)
  await act('p.releaseSave()')
  await check('lateSaveIgnored', 'p.saveDelivered && p.saves === 2 && !p.dialog().innerText.includes("模板已保存") && ' + expired)
  await click('关闭')
  await check('editorDismissed', 'p.button("交接模板")')
  await click('交接模板')
  await check('savedOnce', 'p.saves === 2 && p.find("fieldset select:enabled")?.options.length === 3 && p.find("fieldset textarea").value === ""')
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const report = { version: 1, build: await fingerprint(binary), checks: {} }
const dir = await mkdtemp(join(tmpdir(), 'projects-handoff-'))
const children = []
let browser
try {
  const repo = await createDeliveryRepository(dir)
  const sample = await prepareHandoff(repo)
  const options = { ...repo.env, DASHBORD_PROFILE: 'desktop' }
  const app = await startDashbord(binary, join(dir, 'data'), children, options)
  const host = children[0]
  /** 无参数，在同一临时目录和地址重新启动一次，返回就绪信号。原进程退出失败或地址已被占用时终止。 */
  async function restart() {
    await stop(host)
    await startDashbord(binary, join(dir, 'data'), children, options, Number(new URL(app.base).port))
  }
  const base = await emptyWorkspace(app.api)
  const [item] = await request(app.api, 'POST', base + 'import', { dirs: [repo.repo] })
  const root = base + encodeURIComponent(item.project.id)
  const task = await request(app.api, 'POST', root + '/tasks', {
    title: '交接样本', status: 'todo', remind_minutes: -1, operation_id: randomUUID(),
  })
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  await exercise(app, browser, root, task, sample, report.checks, restart)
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
