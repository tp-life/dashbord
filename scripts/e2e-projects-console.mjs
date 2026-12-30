#!/usr/bin/env node
/** Q39 控制台联验。只启动临时仓库中两个有时限的 Make 目标。日志、运行标识与本机目录不写入报告或备份。 */
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { startChrome, startDashbord } from './lib/e2e-harness.mjs'
import { createDeliveryRepository } from './lib/project-delivery.mjs'
import { emptyWorkspace, fingerprint, request, stop } from './lib/project-sampling.mjs'

/** 接收 name（固定目标名称），返回独立的 Make 规则文本。最多等待九十秒，浏览器意外终止时也能自行退出。 */
function rule(name) {
  return name + ':\n\t@echo ' + name + '-start\n' +
    '\t@n=0; until test -f finish; do n=$$((n+1)); test $$n -lt 90 || exit 1; sleep 1; done\n' +
    '\t@echo ' + name + '-end\n'
}

/** 接收 tab（独立页面）、runs（两个启动回执）、finish（面板关闭后核对进程并放行的回调）。
 * 返回完成信号。只轮询读条件，每次点击和选择仅执行一次，超时或浏览器异常立即中止。
 */
async function exercise(tab, runs, finish) {
  const root = 'document.querySelector("section[aria-label=项目控制台]")'
  const select = 'panel.querySelector("select[aria-label=查看任务]")'
  const toggle = 'panel.querySelector("button[aria-expanded]")'
  const output = 'panel.querySelector("[aria-label=当前任务输出]")?.textContent'
  /** 接收 expr（页面条件字符串），返回等待信号。必须显式返回真，防止浏览器异常被当成成功。 */
  async function check(expr) {
    if (await tab.until('((panel) => !!panel && !!(' + expr + '))(' + root + ')', 10000) !== true) {
      throw new Error('控制台未到达预期状态')
    }
  }
  /** 接收 code（固定页面操作字符串），返回完成信号。找不到指定元素时终止，不能重试点击。 */
  async function act(code) {
    if (await tab.eval('((panel) => { ' + code + '; return true })(' + root + ')') !== true) throw new Error('控制台操作失败')
  }
  /** 接收 index（运行序号）、ended（是否等待结束），返回完成信号。切换时同时检查另一任务的日志未混入当前视图。 */
  async function choose(index, ended = false) {
    const run = runs[index]
    const id = JSON.stringify(run.id)
    await check(select + '?.querySelectorAll("option").length >= 2')
    await act('const item = ' + select + '; item.value = ' + id + '; item.dispatchEvent(new Event("change", { bubbles: true }))')
    const expected = JSON.stringify(run.name + (ended ? '-end' : '-start'))
    const foreign = JSON.stringify(runs[1 - index].name + '-start')
    await check(select + '.value === ' + id + ' && ' + output + '?.includes(' + expected + ') && !' + output + '.includes(' + foreign + ')')
    // 末行可能先于进程退出写入。等待同一条运行的完成回执，避免把最后一行误作成功。
    if (ended) await check(select + '.selectedOptions[0]?.textContent.startsWith("成功")')
  }
  await check(toggle + '?.getAttribute("aria-expanded") === "false"')
  await act('Array.from(panel.querySelectorAll("nav button")).find(b => b.textContent.trim() === "日志").click()')
  await choose(0)
  await act('Array.from(panel.querySelectorAll("button")).find(b => b.textContent.trim() === "暂停跟随").click()')
  await check('panel.innerText.includes("恢复跟随")')
  await choose(1)
  await check('panel.innerText.includes("暂停跟随")')
  await choose(0)
  await check('panel.innerText.includes("恢复跟随")')
  await act(toggle + '.click()')
  await check('!' + select)
  await act('panel.querySelector("[aria-label=关闭控制台，保留任务]").click()')
  await check('!panel.querySelector("nav")')
  await finish()
  await act(toggle + '.click()')
  await choose(0, true)
  await choose(1, true)
}

const binary = resolve(process.argv[2] || 'bin/dashbord')
const build = await fingerprint(binary)
const dir = await mkdtemp(join(tmpdir(), 'projects-console-'))
const children = []
let browser
try {
  const repo = await createDeliveryRepository(dir)
  const names = ['test', 'build']
  await writeFile(join(repo.repo, 'Makefile'), names.map(rule).join('\n'))
  const app = await startDashbord(binary, join(dir, 'data'), children, { ...repo.env, GIT_ALLOW_PROTOCOL: '' })
  const base = await emptyWorkspace(app.api)
  const [local] = await request(app.api, 'POST', base + 'import', { dirs: [repo.repo] })
  const project = local.project?.id
  if (!project || local.existed || local.project.local_dir !== repo.repo) throw new Error('临时项目身份不符')
  const runs = []
  for (const name of names) {
    const run = await request(app.api, 'POST', base + encodeURIComponent(project) + '/scripts/run', { script_id: 'make:' + name })
    if (!run.id || run.project_id !== project || run.name !== name || run.status !== 'running') throw new Error('任务未启动')
    runs.push(run)
  }
  /** 接收 status（预期状态），返回检查完成信号。核对同一批运行的服务端记录，不能只信面板缓存。 */
  async function verify(status) {
    for (const run of runs) {
      const path = base + 'script-runs/' + encodeURIComponent(run.id) + '?project=' + encodeURIComponent(project)
      const result = await request(app.api, 'GET', path)
      if (result.run.id !== run.id || result.run.project_id !== project || result.run.status !== status ||
          !result.output.includes(run.name + '-start')) throw new Error('任务状态或输出不符')
    }
  }
  browser = await startChrome(process.env.CHROME || 'google-chrome-stable', dir, children)
  const tab = await browser.tab(app.base + '/#projects/' + project, { isolated: true, wait: 0 })
  try {
    // 回调无参数，先核对关闭后仍有两个活动进程，再一次性放行。文件不包含项目或运行信息。
    await exercise(tab, runs, async () => {
      await verify('running')
      await writeFile(join(repo.repo, 'finish'), '', { flag: 'wx' })
    })
    await verify('success')
    if (browser.errors.length) throw new Error('浏览器运行错误')
    console.log(JSON.stringify({ version: 1, build, passed: true }))
  } finally {
    await tab.close()
  }
} finally {
  browser?.close()
  await Promise.all(children.reverse().map(stop))
  await rm(dir, { recursive: true, force: true, maxRetries: 3 })
}
